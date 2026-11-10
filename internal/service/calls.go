package service

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"

	"github.com/codemodify/comms-pbx/internal/mailbox"
	"github.com/codemodify/comms-pbx/pbxapi"
)

// Calls implements pbxapi.Calls.
func (thisRef *Service) Calls() pbxapi.Calls { return callsAPI{thisRef} }

type callsAPI struct{ *Service }

// extensions are the extensions a user owns, for whom calls are filtered;
// nil for staff, who see every call of their tenant.
func (thisRef callsAPI) extensions(ctx context.Context, p principal, tenantID string) ([]string, error) {
	if p.sees(tenantID) {
		return nil, nil
	}
	if p.role != pbxapi.RoleUser || tenantID != p.tenantID {
		return nil, pbxapi.ErrForbidden
	}
	objects, err := thisRef.store.Objects(ctx, tenantID, pbxapi.KindExtension)
	if err != nil {
		return nil, err
	}
	mine := []string{}
	for _, o := range objects {
		if o.Extension.UserID == p.user.ID {
			mine = append(mine, o.ID)
		}
	}
	return mine, nil
}

func (thisRef callsAPI) List(ctx context.Context, in pbxapi.CallQuery) ([]pbxapi.CallRecord, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if in.TenantID == "" {
		in.TenantID = p.tenantID
	}
	extensions, err := thisRef.extensions(ctx, p, in.TenantID)
	if err != nil {
		return nil, err
	}
	if in.ExtensionID != "" {
		if extensions != nil && !slices.Contains(extensions, in.ExtensionID) {
			return nil, pbxapi.ErrForbidden
		}
		extensions = []string{in.ExtensionID}
	}
	return thisRef.store.Calls(ctx, in.TenantID, extensions, in.Limit, in.Before)
}

func (thisRef callsAPI) Get(ctx context.Context, id string) (pbxapi.CallRecord, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return pbxapi.CallRecord{}, err
	}
	c, err := thisRef.store.Call(ctx, id)
	if err != nil {
		return pbxapi.CallRecord{}, err
	}
	extensions, err := thisRef.extensions(ctx, p, c.TenantID)
	if err != nil || (extensions != nil && !slices.Contains(extensions, c.ExtensionID) && !slices.Contains(extensions, c.AnsweredBy)) {
		return pbxapi.CallRecord{}, pbxapi.ErrNotFound
	}
	return c, nil
}

// boxes are the voicemail boxes p may see in tenantID: all of them for
// staff, its extensions' for a user.
func (thisRef callsAPI) boxes(ctx context.Context, p principal, tenantID string) ([]pbxapi.Object, error) {
	if !p.sees(tenantID) && (p.role != pbxapi.RoleUser || tenantID != p.tenantID) {
		return nil, pbxapi.ErrForbidden
	}
	boxes, err := thisRef.store.Objects(ctx, tenantID, pbxapi.KindVoicemail)
	if err != nil || p.sees(tenantID) {
		return boxes, err
	}
	extensions, err := thisRef.store.Objects(ctx, tenantID, pbxapi.KindExtension)
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	for _, e := range extensions {
		if e.Extension.UserID == p.user.ID && e.Extension.VoicemailID != "" {
			mine[e.Extension.VoicemailID] = true
		}
	}
	return slices.DeleteFunc(boxes, func(b pbxapi.Object) bool { return !mine[b.ID] }), nil
}

func (thisRef callsAPI) Messages(ctx context.Context, in pbxapi.MessageQuery) ([]pbxapi.Message, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	in.TenantID = cmp.Or(in.TenantID, p.tenantID)
	boxes, err := thisRef.boxes(ctx, p, in.TenantID)
	if err != nil {
		return nil, err
	}
	store := mailbox.Store{Folder: thisRef.telephony.Voicemail}
	out := []pbxapi.Message{}
	found := in.BoxID == ""
	for _, box := range boxes {
		if in.BoxID != "" && box.ID != in.BoxID {
			continue
		}
		found = true
		if thisRef.telephony.Voicemail == "" {
			continue
		}
		messages, err := store.Messages(in.TenantID, box.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range messages {
			out = append(out, pbxapi.Message{ID: m.ID, BoxID: box.ID, From: m.From, At: m.At, New: m.New, Seconds: m.Seconds()})
		}
	}
	if !found {
		return nil, pbxapi.ErrNotFound
	}
	return out, nil
}

// message is a message p may see.
func (thisRef callsAPI) message(ctx context.Context, in pbxapi.MessageRef) (principal, mailbox.Message, string, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return p, mailbox.Message{}, "", err
	}
	tenantID := cmp.Or(in.TenantID, p.tenantID)
	boxes, err := thisRef.boxes(ctx, p, tenantID)
	if err != nil {
		return p, mailbox.Message{}, "", err
	}
	if !slices.ContainsFunc(boxes, func(b pbxapi.Object) bool { return b.ID == in.BoxID }) || thisRef.telephony.Voicemail == "" {
		return p, mailbox.Message{}, "", pbxapi.ErrNotFound
	}
	m, err := mailbox.Store{Folder: thisRef.telephony.Voicemail}.Find(tenantID, in.BoxID, in.ID)
	if errors.Is(err, mailbox.ErrNotFound) {
		err = pbxapi.ErrNotFound
	}
	return p, m, tenantID, err
}

func (thisRef callsAPI) Recording(ctx context.Context, in pbxapi.MessageRef) ([]byte, error) {
	_, m, tenantID, err := thisRef.message(ctx, in)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(m.Path)
	if err != nil {
		return nil, err
	}
	if m.New {
		if err := (mailbox.Store{Folder: thisRef.telephony.Voicemail}).Heard(m); err == nil {
			thisRef.messagesChanged(ctx, tenantID, in.BoxID)
		}
	}
	return data, nil
}

func (thisRef callsAPI) Heard(ctx context.Context, in pbxapi.MessageRef) error {
	_, m, tenantID, err := thisRef.message(ctx, in)
	if err != nil {
		return err
	}
	if err := (mailbox.Store{Folder: thisRef.telephony.Voicemail}).Heard(m); err != nil {
		return err
	}
	thisRef.messagesChanged(ctx, tenantID, in.BoxID)
	return nil
}

func (thisRef callsAPI) DeleteMessage(ctx context.Context, in pbxapi.MessageRef) error {
	p, m, tenantID, err := thisRef.message(ctx, in)
	if err != nil {
		return err
	}
	if err := (mailbox.Store{Folder: thisRef.telephony.Voicemail}).Delete(m); err != nil {
		return err
	}
	thisRef.messagesChanged(ctx, tenantID, in.BoxID)
	return thisRef.record(ctx, p, tenantID, "voicemail.delete", "voicemail/"+in.BoxID, m.ID)
}

// messagesChanged tells the box's phones and the UIs.
func (thisRef *Service) messagesChanged(ctx context.Context, tenantID, boxID string) {
	if thisRef.telephony.SIP != nil {
		thisRef.telephony.SIP.MessageWaiting(tenantID, boxID)
	}
	thisRef.changed(ctx, pbxapi.Change{Kind: "voicemail", ID: boxID, TenantID: tenantID, Op: "updated"})
}
