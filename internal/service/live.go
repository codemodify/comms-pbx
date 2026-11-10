package service

import (
	"context"
	"net/netip"

	"github.com/codemodify/comms-pbx/internal/guard"
	"github.com/codemodify/comms-pbx/internal/registrar"
	"github.com/codemodify/comms-pbx/pbxapi"
)

// Telephony are the SIP side's state (internal/sipserver): the credentials
// of every tenant's devices, where they are registered, the guard against
// scanners, the voicemail boxes' folder, and the SIP server.
type Telephony struct {
	Directory *registrar.Directory
	Location  *registrar.Location
	Guard     *guard.Guard
	Voicemail string // internal/mailbox's folder
	SIP       SIP
}

// SIP is what the service asks of the SIP server: how a tenant's trunks
// stand, and to tell a box's phones its messages changed.
type SIP interface {
	TrunkStates(tenantID string) []pbxapi.TrunkStatus
	MessageWaiting(tenantID, boxID string)
}

// SetSIP gives the service the SIP server, once it runs.
func (thisRef *Service) SetSIP(sip SIP) { thisRef.telephony.SIP = sip }

func (thisRef liveAPI) Trunks(ctx context.Context, tenantID string) ([]pbxapi.TrunkStatus, error) {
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
	if thisRef.telephony.SIP == nil {
		return []pbxapi.TrunkStatus{}, nil
	}
	return thisRef.telephony.SIP.TrunkStates(tenantID), nil
}

// SetTelephony gives the service the SIP side's state, and loads every
// tenant's credentials into the directory.
func (thisRef *Service) SetTelephony(ctx context.Context, t Telephony) error {
	thisRef.telephony = t
	tenants, err := thisRef.store.Tenants(ctx)
	if err != nil {
		return err
	}
	for _, tenant := range tenants {
		if err := thisRef.reloadDirectory(ctx, tenant.ID); err != nil {
			return err
		}
	}
	return nil
}

// reloadDirectory loads a tenant's devices' credentials again, after its
// configuration or its state changed.
func (thisRef *Service) reloadDirectory(ctx context.Context, tenantID string) error {
	if thisRef.telephony.Directory == nil {
		return nil
	}
	tenant, err := thisRef.store.Tenant(ctx, tenantID)
	if err != nil || tenant.Disabled {
		thisRef.telephony.Directory.Forget(tenantID)
		if thisRef.telephony.Location != nil {
			thisRef.telephony.Location.UnregisterTenant(tenantID)
		}
		return nil
	}
	devices, err := thisRef.store.Objects(ctx, tenantID, pbxapi.KindDevice)
	if err != nil {
		return err
	}
	trunks, err := thisRef.store.Objects(ctx, tenantID, pbxapi.KindTrunk)
	if err != nil {
		return err
	}
	thisRef.telephony.Directory.Load(tenantID, tenant.Slug, append(devices, trunks...))
	return nil
}

// Live implements pbxapi.Live.
func (thisRef *Service) Live() pbxapi.Live { return liveAPI{thisRef} }

type liveAPI struct{ *Service }

func (thisRef liveAPI) Registrations(ctx context.Context, tenantID string) ([]pbxapi.Registration, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if tenantID == "" {
		tenantID = p.tenantID
	}
	var owned map[string]bool
	if !p.sees(tenantID) {
		if p.role != pbxapi.RoleUser || tenantID != p.tenantID {
			return nil, pbxapi.ErrForbidden
		}
		if owned, err = (configAPI{thisRef.Service}).mine(ctx, p); err != nil {
			return nil, err
		}
	}
	out := []pbxapi.Registration{}
	if thisRef.telephony.Location == nil {
		return out, nil
	}
	for _, b := range thisRef.telephony.Location.Tenant(tenantID) {
		if owned != nil && !owned[b.DeviceID] {
			continue
		}
		r := pbxapi.Registration{DeviceID: b.DeviceID, ExtensionID: b.ExtensionID, Contact: b.Contact,
			Source: b.Source.String(), Transport: b.Transport, UserAgent: b.UserAgent, Registered: b.Registered, Expires: b.Expires}
		switch {
		case b.Qualified.IsZero():
		case b.Reachable:
			r.Status, r.RoundTripMs = pbxapi.StatusReachable, float64(b.RoundTrip.Microseconds())/1000
		default:
			r.Status = pbxapi.StatusUnreachable
		}
		out = append(out, r)
	}
	return out, nil
}

// RegistrationsChanged tells the clients that may see them that a
// tenant's registrations changed: a phone registered, left, or stopped
// answering.
func (thisRef *Service) RegistrationsChanged(ctx context.Context, tenantID string) {
	thisRef.changed(ctx, pbxapi.Change{Kind: "registration", TenantID: tenantID, Op: "updated"})
}

func (thisRef liveAPI) Bans(ctx context.Context) ([]pbxapi.Ban, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if !p.provider() {
		return nil, pbxapi.ErrForbidden
	}
	out := []pbxapi.Ban{}
	if thisRef.telephony.Guard == nil {
		return out, nil
	}
	for _, b := range thisRef.telephony.Guard.Bans() {
		out = append(out, pbxapi.Ban{Address: b.Address.String(), Until: b.Until, Reason: b.Reason, Count: b.Count})
	}
	return out, nil
}

func (thisRef liveAPI) Unban(ctx context.Context, address string) error {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return err
	}
	if !p.provider() {
		return pbxapi.ErrForbidden
	}
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return invalid("address %q", address)
	}
	if thisRef.telephony.Guard != nil {
		thisRef.telephony.Guard.Unban(ip)
	}
	return thisRef.record(ctx, p, "", "guard.unban", "address/"+ip.String(), "")
}
