package service_test

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/registrar"
	"github.com/codemodify/comms-pbx/pbxapi"
)

func TestDirectoryFollowsTheConfiguration(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme"}))
	ext := must(local.config.Put(ctx, pbxapi.Object{TenantID: acme.ID, Kind: pbxapi.KindExtension, Name: "Alice", Number: "201", Extension: &pbxapi.Extension{}}))
	phone := must(local.config.Put(ctx, pbxapi.Object{TenantID: acme.ID, Kind: pbxapi.KindDevice, Name: "desk", Device: &pbxapi.Device{ExtensionID: ext.ID, Username: "alice201"}}))

	credential, err := telephony.Directory.Lookup(acme.ID, "alice201")
	if err != nil || credential.Secret != phone.Device.Secret || credential.ExtensionID != ext.ID {
		t.Fatalf("a new device's credential: %+v, %v", credential, err)
	}
	phone.Device.Secret = "a new secret of length"
	must(local.config.Put(ctx, phone))
	if credential, _ := telephony.Directory.Lookup(acme.ID, "alice201"); credential.Secret != "a new secret of length" {
		t.Fatal("a changed secret not taken")
	}
	acme.Disabled = true
	must(local.tenants.Update(ctx, acme))
	if _, err := telephony.Directory.Lookup(acme.ID, "alice201"); !errors.Is(err, registrar.ErrUnknownUser) {
		t.Fatal("a disabled tenant's device can register")
	}
	acme.Disabled = false
	must(local.tenants.Update(ctx, acme))
	telephony.Location.Register(registrar.Binding{TenantID: acme.ID, DeviceID: phone.ID, ExtensionID: ext.ID, Contact: "sip:alice201@10.0.0.2",
		Source: netip.MustParseAddrPort("10.0.0.2:5060"), Transport: "udp", Expires: time.Now().Add(time.Hour)}, 1)
	if registrations := must(local.live.Registrations(ctx, acme.ID)); len(registrations) != 1 || registrations[0].Source != "10.0.0.2:5060" {
		t.Fatalf("registrations %+v", registrations)
	}
	telephony.Location.Qualified(phone.ID, "sip:alice201@10.0.0.2", true, 12500*time.Microsecond)
	if r := must(local.live.Registrations(ctx, acme.ID)); r[0].Status != pbxapi.StatusReachable || r[0].RoundTripMs != 12.5 {
		t.Fatalf("qualified: %+v", r[0])
	}
	telephony.Location.Qualified(phone.ID, "sip:alice201@10.0.0.2", false, 0)
	if r := must(local.live.Registrations(ctx, acme.ID)); r[0].Status != pbxapi.StatusUnreachable || r[0].RoundTripMs != 0 {
		t.Fatalf("not answering: %+v", r[0])
	}
	// a digest choice that is none
	bad := phone
	bad.Device.Digest = "sha-1"
	if _, err := local.config.Put(ctx, bad); !errors.Is(err, pbxapi.ErrInvalid) {
		t.Fatalf("digest sha-1: %v", err)
	}
	phone = must(local.config.Get(ctx, phone.ID))
	// moved to another extension, the phone's registration ends
	other := must(local.config.Put(ctx, pbxapi.Object{TenantID: acme.ID, Kind: pbxapi.KindExtension, Name: "Bob", Number: "202", Extension: &pbxapi.Extension{}}))
	phone = must(local.config.Get(ctx, phone.ID))
	phone.Device.ExtensionID = other.ID
	must(local.config.Put(ctx, phone))
	if len(telephony.Location.Device(phone.ID)) != 0 {
		t.Fatal("a phone moved to another extension stays registered to the first")
	}
	if err := local.config.Delete(ctx, phone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := telephony.Directory.Lookup(acme.ID, "alice201"); !errors.Is(err, registrar.ErrUnknownUser) {
		t.Fatal("a deleted device can register")
	}
	if registrations := must(local.live.Registrations(ctx, acme.ID)); len(registrations) != 0 {
		t.Fatal("a deleted device stays registered")
	}

	// bans: providers only
	for range 10 {
		telephony.Guard.Failed(netip.MustParseAddr("198.51.100.7"), "REGISTER 401")
	}
	bans := must(local.live.Bans(ctx))
	if len(bans) != 1 || bans[0].Address != "198.51.100.7" {
		t.Fatalf("bans %+v", bans)
	}
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "alice", Role: pbxapi.RoleAdmin, Password: password}))
	anonymous := must(connect(t, pbx.network, ""))
	alice := must(connect(t, pbx.network, must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "alice@acme", Password: password})).Token))
	_, err = alice.live.Bans(ctx)
	wantErr(t, "an admin reads the bans", err, pbxapi.ErrForbidden)
	if err := local.live.Unban(ctx, "198.51.100.7"); err != nil || telephony.Guard.Banned(netip.MustParseAddr("198.51.100.7")) {
		t.Fatalf("unban: %v", err)
	}
}
