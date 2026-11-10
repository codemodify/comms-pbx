package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/internal/store"
	"github.com/codemodify/comms-pbx/pbxapi"
)

// Config implements pbxapi.Config.
func (thisRef *Service) Config() pbxapi.Config { return configAPI{thisRef} }

type configAPI struct{ *Service }

// mine are the objects a user owns: their extensions, those extensions'
// devices and voicemail boxes.
func (thisRef configAPI) mine(ctx context.Context, p principal) (map[string]bool, error) {
	objects, err := thisRef.store.Objects(ctx, p.tenantID, "")
	if err != nil {
		return nil, err
	}
	owned := map[string]bool{}
	shared := map[string]bool{} // voicemail boxes of others' extensions too
	for _, o := range objects {
		if o.Kind != pbxapi.KindExtension {
			continue
		}
		if o.Extension.UserID == p.user.ID {
			owned[o.ID] = true
			if o.Extension.VoicemailID != "" {
				owned[o.Extension.VoicemailID] = true
			}
		} else if o.Extension.VoicemailID != "" {
			shared[o.Extension.VoicemailID] = true
		}
	}
	for box := range shared {
		delete(owned, box) // a shared box is the admin's to change
	}
	for _, o := range objects {
		if o.Kind == pbxapi.KindDevice && owned[o.Device.ExtensionID] {
			owned[o.ID] = true
		}
	}
	return owned, nil
}

// shown is o as p may see it: secrets kept from those who neither manage
// the tenant nor own the object.
func shown(p principal, o pbxapi.Object, owned bool) pbxapi.Object {
	if p.manages(o.TenantID) || owned {
		return o
	}
	switch {
	case o.Device != nil:
		device := *o.Device
		device.Secret = ""
		o.Device = &device
	case o.Trunk != nil:
		trunk := *o.Trunk
		trunk.Secret = ""
		o.Trunk = &trunk
	case o.Voicemail != nil:
		voicemail := *o.Voicemail
		voicemail.PIN = ""
		o.Voicemail = &voicemail
	case o.HTTPLookup != nil:
		lookup := *o.HTTPLookup
		lookup.Headers = nil
		o.HTTPLookup = &lookup
	}
	return o
}

func (thisRef configAPI) List(ctx context.Context, in pbxapi.ObjectQuery) ([]pbxapi.Object, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if in.TenantID == "" {
		in.TenantID = p.tenantID
	}
	var owned map[string]bool
	if !p.sees(in.TenantID) {
		if p.role != pbxapi.RoleUser || in.TenantID != p.tenantID {
			return nil, pbxapi.ErrForbidden
		}
		if owned, err = thisRef.mine(ctx, p); err != nil {
			return nil, err
		}
	}
	if in.Kind != "" && !slices.Contains(pbxapi.Kinds, in.Kind) {
		return nil, invalid("kind %q", in.Kind)
	}
	objects, err := thisRef.store.Objects(ctx, in.TenantID, in.Kind)
	if err != nil {
		return nil, err
	}
	out := objects[:0]
	for _, o := range objects {
		if owned == nil || owned[o.ID] {
			out = append(out, shown(p, o, owned[o.ID]))
		}
	}
	return out, nil
}

// readable is object id when p may read it, and whether p owns it.
func (thisRef configAPI) readable(ctx context.Context, p principal, id string) (pbxapi.Object, bool, error) {
	o, err := thisRef.store.Object(ctx, id)
	if err != nil {
		return pbxapi.Object{}, false, err
	}
	if p.sees(o.TenantID) {
		return o, false, nil
	}
	if p.role == pbxapi.RoleUser && o.TenantID == p.tenantID {
		owned, err := thisRef.mine(ctx, p)
		if err != nil {
			return pbxapi.Object{}, false, err
		}
		if owned[o.ID] {
			return o, true, nil
		}
	}
	return pbxapi.Object{}, false, pbxapi.ErrNotFound
}

func (thisRef configAPI) Get(ctx context.Context, id string) (pbxapi.Object, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return pbxapi.Object{}, err
	}
	o, owned, err := thisRef.readable(ctx, p, id)
	if err != nil {
		return pbxapi.Object{}, err
	}
	return shown(p, o, owned), nil
}

func (thisRef configAPI) Put(ctx context.Context, in pbxapi.Object) (pbxapi.Object, error) {
	kept, err := thisRef.PutMany(ctx, []pbxapi.Object{in})
	if err != nil {
		return pbxapi.Object{}, err
	}
	return kept[0], nil
}

// maxBatch bounds PutMany: a tenant's import, not a database's.
const maxBatch = 5000

func (thisRef configAPI) PutMany(ctx context.Context, in []pbxapi.Object) ([]pbxapi.Object, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if len(in) == 0 || len(in) > maxBatch {
		return nil, invalid("1 to %d objects at once", maxBatch)
	}
	puts := make([]store.Put, len(in))
	ops := make([]string, len(in))
	// devices whose registrations end: disabled, moved to another
	// extension, or given another secret or username
	var unregister []string
	for i, o := range in {
		if o.TenantID == "" {
			o.TenantID = p.tenantID
		}
		if !p.manages(o.TenantID) {
			if o, err = thisRef.selfService(ctx, p, o); err != nil {
				return nil, err
			}
		}
		if o.TenantID == "" {
			return nil, invalid("an object belongs to a tenant")
		}
		if _, err := thisRef.store.Tenant(ctx, o.TenantID); err != nil {
			return nil, err
		}
		if err := model.Normalize(&o); err != nil {
			return nil, fmt.Errorf("%s %q: %w", o.Kind, o.Name, err)
		}
		if o.Kind == pbxapi.KindExtension && o.Extension.UserID != "" {
			user, err := thisRef.store.User(ctx, o.Extension.UserID)
			if err != nil || user.TenantID != o.TenantID {
				return nil, invalid("extension %q: its user is not the tenant's", o.Name)
			}
		}
		ops[i] = "updated"
		old, err := thisRef.store.Object(ctx, o.ID)
		if o.ID == "" || errors.Is(err, pbxapi.ErrNotFound) {
			ops[i] = "created"
		} else if err == nil && old.Kind == pbxapi.KindDevice && o.Device != nil && (o.Disabled ||
			old.Device.ExtensionID != o.Device.ExtensionID || old.Device.Secret != o.Device.Secret || old.Device.Username != o.Device.Username) {
			unregister = append(unregister, o.ID)
		}
		puts[i] = store.Put{Object: o, Claims: model.Claims(o), Refs: model.Refs(o), Assign: p.provider()}
	}
	kept, err := thisRef.store.PutObjects(ctx, puts)
	if err != nil {
		return nil, err
	}
	reload := map[string]bool{}
	for _, o := range kept {
		if o.Kind == pbxapi.KindDevice || o.Kind == pbxapi.KindTrunk {
			reload[o.TenantID] = true
		}
	}
	for tenantID := range reload {
		if err := thisRef.reloadDirectory(ctx, tenantID); err != nil {
			return nil, err
		}
	}
	if thisRef.telephony.Location != nil {
		for _, id := range unregister {
			thisRef.telephony.Location.Unregister(id)
		}
	}
	for i, o := range kept {
		if err := thisRef.record(ctx, p, o.TenantID, "object."+strings.TrimSuffix(ops[i], "d"), o.Kind+"/"+o.ID, o.Name); err != nil {
			return nil, err
		}
		thisRef.changed(ctx, pbxapi.Change{Kind: "object", ID: o.ID, TenantID: o.TenantID, Op: ops[i]})
	}
	return kept, nil
}

// selfService is what a user may change of their own objects, laid over
// the object as kept: an extension's DND, call waiting and forwarding; a
// voicemail box's PIN, e-mail and attachments.
func (thisRef configAPI) selfService(ctx context.Context, p principal, in pbxapi.Object) (pbxapi.Object, error) {
	if p.role != pbxapi.RoleUser || in.ID == "" {
		return pbxapi.Object{}, pbxapi.ErrForbidden
	}
	kept, owned, err := thisRef.readable(ctx, p, in.ID)
	if err != nil {
		return pbxapi.Object{}, err
	}
	if !owned {
		return pbxapi.Object{}, pbxapi.ErrForbidden
	}
	switch {
	case kept.Kind == pbxapi.KindExtension && in.Extension != nil:
		e := *kept.Extension
		e.DND, e.NoCallWaiting = in.Extension.DND, in.Extension.NoCallWaiting
		e.ForwardAlways, e.ForwardBusy, e.ForwardNoAnswer = in.Extension.ForwardAlways, in.Extension.ForwardBusy, in.Extension.ForwardNoAnswer
		kept.Extension = &e
	case kept.Kind == pbxapi.KindVoicemail && in.Voicemail != nil:
		v := *kept.Voicemail
		v.PIN, v.Email, v.Attach, v.DeleteAfterEmail = in.Voicemail.PIN, in.Voicemail.Email, in.Voicemail.Attach, in.Voicemail.DeleteAfterEmail
		kept.Voicemail = &v
	default:
		return pbxapi.Object{}, pbxapi.ErrForbidden
	}
	return kept, nil
}

func (thisRef configAPI) Delete(ctx context.Context, id string) error {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return err
	}
	o, err := thisRef.store.Object(ctx, id)
	if err != nil {
		return err
	}
	if !p.manages(o.TenantID) {
		if p.sees(o.TenantID) {
			return pbxapi.ErrForbidden
		}
		return pbxapi.ErrNotFound
	}
	if err := thisRef.store.DeleteObject(ctx, id); err != nil {
		return err
	}
	if o.Kind == pbxapi.KindDevice || o.Kind == pbxapi.KindTrunk {
		if err := thisRef.reloadDirectory(ctx, o.TenantID); err != nil {
			return err
		}
	}
	if o.Kind == pbxapi.KindDevice {
		if thisRef.telephony.Location != nil {
			thisRef.telephony.Location.Unregister(o.ID)
		}
	}
	if err := thisRef.record(ctx, p, o.TenantID, "object.delete", o.Kind+"/"+o.ID, o.Name); err != nil {
		return err
	}
	thisRef.changed(ctx, pbxapi.Change{Kind: "object", ID: o.ID, TenantID: o.TenantID, Op: "deleted"})
	return nil
}

func (thisRef configAPI) UsedBy(ctx context.Context, id string) ([]pbxapi.Object, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	o, err := thisRef.store.Object(ctx, id)
	if err != nil {
		return nil, err
	}
	if !p.sees(o.TenantID) {
		return nil, pbxapi.ErrNotFound
	}
	users, err := thisRef.store.UsedBy(ctx, id)
	for i := range users {
		users[i] = shown(p, users[i], false)
	}
	return users, err
}

// graph is a tenant's objects, for p who sees them.
func (thisRef configAPI) graph(ctx context.Context, tenantID string) (*model.Graph, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if tenantID == "" {
		tenantID = p.tenantID
	}
	if !p.sees(tenantID) {
		return nil, pbxapi.ErrForbidden
	}
	objects, err := thisRef.store.Objects(ctx, tenantID, "")
	if err != nil {
		return nil, err
	}
	return model.NewGraph(objects), nil
}

func (thisRef configAPI) Check(ctx context.Context, tenantID string) ([]pbxapi.Problem, error) {
	g, err := thisRef.graph(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	problems := g.Check()
	if problems == nil {
		problems = []pbxapi.Problem{}
	}
	return problems, nil
}

func (thisRef configAPI) Trace(ctx context.Context, in pbxapi.TraceInput) (pbxapi.Trace, error) {
	g, err := thisRef.graph(ctx, in.TenantID)
	if err != nil {
		return pbxapi.Trace{}, err
	}
	if in.To == "" {
		return pbxapi.Trace{}, invalid("a trace is of a call to a number")
	}
	if in.At.IsZero() {
		in.At = thisRef.now()
	}
	if in.At.Before(time.Date(1970, 1, 2, 0, 0, 0, 0, time.UTC)) {
		return pbxapi.Trace{}, fmt.Errorf("%w: time %v", pbxapi.ErrInvalid, in.At)
	}
	return engine.Trace(g, in), nil
}
