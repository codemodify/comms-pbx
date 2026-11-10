package sipserver

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/pbxapi"
	sip "goframework.io/networking-sip"
	"goframework.io/networking-sip/dialog"
	"goframework.io/networking-sip/digest"
)

// trunk is a tenant's trunk as pbxd reaches it (design D12's milestone
// 5): a registering trunk's registration (networking-sip's Register,
// refreshed and retried by it), and the addresses its calls come from.
type trunk struct {
	object       pbxapi.Object
	registration *dialog.Registration
	addresses    []netip.Addr   // its host's
	networks     []netip.Prefix // its AllowFrom
	resolved     error
}

// registrar is the URI a trunk's requests go to: its host, port and
// transport.
func registrarURI(t *pbxapi.Trunk) string {
	uri := "sip:" + t.Host
	if t.Port != 0 {
		uri += fmt.Sprintf(":%d", t.Port)
	}
	if t.Transport != "" && t.Transport != "udp" {
		uri += ";transport=" + t.Transport
	}
	return uri
}

// credentials answer a trunk's challenges.
func credentials(t *pbxapi.Trunk) *digest.Client {
	return digest.NewClient(func(string) (string, string, bool) {
		return cmp.Or(t.AuthUsername, t.Username), t.Secret, t.Secret != ""
	})
}

// syncTrunks keeps the trunks as the directory has them: each Load
// (a trunk added, changed or removed), and every five minutes (their
// hosts' addresses looked up again).
func (thisRef *Server) syncTrunks(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	thisRef.loadTrunks(ctx, false)
	for {
		select {
		case <-ctx.Done():
			thisRef.closeTrunks()
			return
		case <-thisRef.settings.Directory.Changed():
			thisRef.loadTrunks(ctx, false)
		case <-ticker.C:
			thisRef.loadTrunks(ctx, true)
		}
	}
}

func (thisRef *Server) loadTrunks(ctx context.Context, resolve bool) {
	objects := thisRef.settings.Directory.Trunks()
	thisRef.trunkMutex.Lock()
	old := thisRef.trunks
	thisRef.trunkMutex.Unlock()
	fresh := map[string]*trunk{}
	for _, o := range objects {
		if t, ok := old[o.ID]; ok && reflect.DeepEqual(*t.object.Trunk, *o.Trunk) {
			if resolve {
				t.addresses, t.resolved = lookup(ctx, o.Trunk.Host)
			}
			t.object = o
			fresh[o.ID] = t
			continue
		}
		if t, ok := old[o.ID]; ok {
			t.close()
		}
		fresh[o.ID] = thisRef.openTrunk(ctx, o)
	}
	for id, t := range old {
		if _, kept := fresh[id]; !kept {
			t.close()
		}
	}
	thisRef.trunkMutex.Lock()
	thisRef.trunks = fresh
	thisRef.trunkMutex.Unlock()
}

func (thisRef *Server) openTrunk(ctx context.Context, o pbxapi.Object) *trunk {
	t := &trunk{object: o}
	t.addresses, t.resolved = lookup(ctx, o.Trunk.Host)
	for _, network := range o.Trunk.AllowFrom {
		if prefix, err := netip.ParsePrefix(network); err == nil {
			t.networks = append(t.networks, prefix)
		}
	}
	if o.Trunk.Mode == pbxapi.TrunkRegister {
		registration, err := dialog.Register(thisRef.stack, dialog.RegistrationSettings{
			Registrar:   registrarURI(o.Trunk),
			AOR:         fmt.Sprintf("<sip:%s@%s>", o.Trunk.Username, cmp.Or(o.Trunk.FromDomain, o.Trunk.Host)),
			Credentials: credentials(o.Trunk),
			OnState: func(state dialog.RegistrationState) {
				if thisRef.settings.Log != nil && (state.Status == dialog.Registered || state.Status == dialog.RegistrationFailed) {
					thisRef.settings.Log.Infof("trunk %q: %s", o.Name, describe(state))
				}
			},
		})
		if err != nil && thisRef.settings.Log != nil {
			thisRef.settings.Log.Warningf("trunk %q: %v", o.Name, err)
		}
		t.registration = registration
	}
	return t
}

func lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if address, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{address.Unmap()}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	for i := range addresses {
		addresses[i] = addresses[i].Unmap()
	}
	return addresses, err
}

func (thisRef *trunk) close() {
	if thisRef.registration != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = thisRef.registration.Close(ctx)
	}
}

func (thisRef *Server) closeTrunks() {
	thisRef.trunkMutex.Lock()
	trunks := thisRef.trunks
	thisRef.trunks = nil
	thisRef.trunkMutex.Unlock()
	for _, t := range trunks {
		t.close()
	}
}

// trunkFrom is the trunk a request over flow comes from: its source in
// the trunk's AllowFrom, among its host's addresses, or the address its
// registration was answered from.
func (thisRef *Server) trunkFrom(flow sip.Flow) *trunk {
	source := flow.Remote.Addr().Unmap()
	thisRef.trunkMutex.Lock()
	defer thisRef.trunkMutex.Unlock()
	for _, t := range thisRef.trunks {
		if slices.ContainsFunc(t.networks, func(p netip.Prefix) bool { return p.Contains(source) }) {
			return t
		}
	}
	for _, t := range thisRef.trunks {
		if len(t.networks) == 0 && slices.Contains(t.addresses, source) {
			return t
		}
		if t.registration != nil && t.registration.State().Flow.Remote.Addr().Unmap() == source {
			return t
		}
	}
	return nil
}

// trunk is a trunk by ID.
func (thisRef *Server) trunk(id string) *trunk {
	thisRef.trunkMutex.Lock()
	defer thisRef.trunkMutex.Unlock()
	return thisRef.trunks[id]
}

// TrunkStates are how a tenant's trunks stand (pbxapi.Live's Trunks).
func (thisRef *Server) TrunkStates(tenantID string) []pbxapi.TrunkStatus {
	thisRef.trunkMutex.Lock()
	defer thisRef.trunkMutex.Unlock()
	out := []pbxapi.TrunkStatus{}
	for _, t := range thisRef.trunks {
		if t.object.TenantID != tenantID {
			continue
		}
		status := pbxapi.TrunkStatus{TrunkID: t.object.ID, State: pbxapi.TrunkReady}
		for _, a := range t.addresses {
			status.Addresses = append(status.Addresses, a.String())
		}
		for _, n := range t.networks {
			status.Addresses = append(status.Addresses, n.String())
		}
		if t.resolved != nil {
			status.Detail = t.resolved.Error()
		}
		if t.registration != nil {
			state := t.registration.State()
			status.State, status.Detail = pbxapi.TrunkRegistering, describe(state)
			switch {
			case state.Status == dialog.Registered || state.Status == dialog.Refreshing:
				status.State, status.Expires = pbxapi.TrunkRegistered, state.Expires
			case state.Failures > 0:
				status.State = pbxapi.TrunkFailed
			}
		}
		out = append(out, status)
	}
	slices.SortFunc(out, func(a, b pbxapi.TrunkStatus) int { return strings.Compare(a.TrunkID, b.TrunkID) })
	return out
}

func describe(state dialog.RegistrationState) string {
	switch {
	case state.Response != nil && !state.Response.Success():
		return fmt.Sprintf("%d %s", state.Response.StatusCode, state.Response.Reason)
	case state.Err != nil:
		return state.Err.Error()
	case state.Status == dialog.Registered:
		return "registered until " + state.Expires.Local().Format(time.TimeOnly)
	}
	return state.Status.String()
}

// e164 is a number a trunk gives, in E.164 as pbxd keeps DIDs: "+" added
// to its e164noplus, its country code to its national form.
func e164(t *pbxapi.Trunk, number string) string {
	number = strings.TrimSpace(number)
	if number == "" || strings.HasPrefix(number, "+") {
		return number
	}
	if strings.Trim(number, "0123456789") != "" {
		return number // a name, not a number
	}
	switch t.NumberFormat {
	case pbxapi.NumberNational:
		return "+" + t.CountryCode + strings.TrimLeft(number, "0")
	default:
		return "+" + number
	}
}

// fromNumber is the number a call out through a trunk shows: the caller's
// own outside number in the trunk's form.
func fromNumber(t *pbxapi.Trunk, number string) string {
	if number == "" {
		return t.Username
	}
	return model.FormatFor(*t, number)
}
