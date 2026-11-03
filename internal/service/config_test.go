package service_test

import (
	"context"
	"strings"
	"testing"

	"github.com/codemodify/comms-pbx/pbxapi"
)

func TestConfigRoles(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme"}))
	globex := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "globex", Name: "Globex"}))
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "alice", Role: pbxapi.RoleAdmin, Password: password}))
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "olga", Role: pbxapi.RoleOperator, Password: password}))
	bob := must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "bob", Role: pbxapi.RoleUser, Password: password}))
	anonymous := must(connect(t, pbx.network, ""))
	as := func(login string) apis {
		signed := must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: login, Password: password}))
		return must(connect(t, pbx.network, signed.Token))
	}
	alice, olga, bobAPIs := as("alice@acme"), as("olga@acme"), as("bob@acme")

	// alice builds: bob's voicemail, extension and phone; an IVR
	vm := must(alice.config.Put(ctx, pbxapi.Object{Kind: pbxapi.KindVoicemail, Name: "Bob", Voicemail: &pbxapi.Voicemail{PIN: "1234"}}))
	if vm.TenantID != acme.ID {
		t.Fatalf("the voicemail is %q's, want acme's", vm.TenantID)
	}
	ext := must(alice.config.Put(ctx, pbxapi.Object{Kind: pbxapi.KindExtension, Name: "Bob", Number: "202",
		Extension: &pbxapi.Extension{UserID: bob.ID, VoicemailID: vm.ID}}))
	phone := must(alice.config.Put(ctx, pbxapi.Object{Kind: pbxapi.KindDevice, Name: "Bob's desk", Device: &pbxapi.Device{ExtensionID: ext.ID}}))
	if phone.Device.Secret == "" {
		t.Fatal("no secret made")
	}
	menu := must(alice.config.Put(ctx, pbxapi.Object{Kind: pbxapi.KindIVR, Name: "Menu", Number: "500", IVR: &pbxapi.IVR{
		Options:   []pbxapi.IVROption{{Digits: "1", Destination: pbxapi.Destination{Kind: pbxapi.KindExtension, ID: ext.ID}}},
		OnTimeout: pbxapi.Destination{Kind: pbxapi.KindExtension, ID: ext.ID}, OnInvalid: pbxapi.Destination{Kind: pbxapi.DestHangup}}}))
	_, err := alice.config.Put(ctx, pbxapi.Object{TenantID: globex.ID, Kind: pbxapi.KindVoicemail, Name: "x", Voicemail: &pbxapi.Voicemail{}})
	wantErr(t, "alice builds in globex", err, pbxapi.ErrForbidden)
	_, err = alice.config.Put(ctx, pbxapi.Object{Kind: pbxapi.KindExtension, Name: "x", Number: "203", Extension: &pbxapi.Extension{UserID: "nobody"}})
	wantErr(t, "an extension of a stranger", err, pbxapi.ErrInvalid)
	err = alice.config.Delete(ctx, ext.ID)
	wantErr(t, "deleting an extension in use", err, pbxapi.ErrInUse)
	if users := must(alice.config.UsedBy(ctx, ext.ID)); len(users) != 2 {
		t.Fatalf("the extension is used by %d, want the phone and the IVR", len(users))
	}

	// a trace, across the wire
	trace := must(alice.config.Trace(ctx, pbxapi.TraceInput{To: "500", ExtensionID: ext.ID, Digits: []string{"1"}, Answer: true}))
	if trace.End != "answered" {
		t.Fatalf("trace %+v", trace)
	}
	problems := must(alice.config.Check(ctx, ""))
	for _, problem := range problems {
		if problem.Severity == "error" {
			t.Fatalf("problem %+v", problem)
		}
	}

	// another tenant's number is not acme's to take, and whose it is stays
	// unsaid
	must(local.config.Put(ctx, pbxapi.Object{TenantID: globex.ID, Kind: pbxapi.KindTrunk, Name: "Globex carrier", ID: "globex-trunk",
		Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkIP, Host: "sip.example.com"}}))
	must(local.config.Put(ctx, pbxapi.Object{TenantID: globex.ID, Kind: pbxapi.KindDID, Name: "Globex secret line", Number: "+12125550100", DID: &pbxapi.DID{TrunkID: "globex-trunk"}}))
	must(alice.config.Put(ctx, pbxapi.Object{Kind: pbxapi.KindTrunk, Name: "Acme carrier", ID: "acme-trunk", Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkIP, Host: "sip.example.com"}}))
	_, err = alice.config.Put(ctx, pbxapi.Object{Kind: pbxapi.KindDID, Name: "x", Number: "+12125550100", DID: &pbxapi.DID{TrunkID: "acme-trunk"}})
	wantErr(t, "another tenant's DID", err, pbxapi.ErrForbidden)
	if strings.Contains(err.Error(), "Globex") {
		t.Fatalf("the error names globex's object: %v", err)
	}

	// olga reads, without secrets, and changes nothing
	if got := must(olga.config.Get(ctx, phone.ID)); got.Device.Secret != "" || got.Device.Username == "" {
		t.Fatalf("olga sees the phone as %+v", got.Device)
	}
	if got := must(olga.config.Get(ctx, vm.ID)); got.Voicemail.PIN != "" {
		t.Fatal("olga sees bob's PIN")
	}
	_, err = olga.config.Put(ctx, menu)
	wantErr(t, "olga changes the IVR", err, pbxapi.ErrForbidden)

	// bob sees his own three, with his phone's secret; sets DND and his
	// PIN, and nothing else
	mine := must(bobAPIs.config.List(ctx, pbxapi.ObjectQuery{}))
	if len(mine) != 3 {
		t.Fatalf("bob sees %d objects, want his extension, phone and voicemail", len(mine))
	}
	if got := must(bobAPIs.config.Get(ctx, phone.ID)); got.Device.Secret != phone.Device.Secret {
		t.Fatal("bob cannot see his own phone's secret")
	}
	_, err = bobAPIs.config.Get(ctx, menu.ID)
	wantErr(t, "bob reads the IVR", err, pbxapi.ErrNotFound)
	changed := ext
	changed.Number, changed.Extension = "299", &pbxapi.Extension{DND: true, ForwardBusy: "500", ClassOfServID: "whatever"}
	got := must(bobAPIs.config.Put(ctx, changed))
	if !got.Extension.DND || got.Extension.ForwardBusy != "500" || got.Number != "202" || got.Extension.VoicemailID != vm.ID || got.Extension.ClassOfServID != "" {
		t.Fatalf("bob's self-service changed %+v (number %s)", got.Extension, got.Number)
	}
	pin := must(bobAPIs.config.Get(ctx, vm.ID))
	pin.Voicemail.PIN = "98765"
	if got := must(bobAPIs.config.Put(ctx, pin)); got.Voicemail.PIN != "98765" {
		t.Fatal("bob's PIN unchanged")
	}
	_, err = bobAPIs.config.Put(ctx, phone)
	wantErr(t, "bob changes his phone", err, pbxapi.ErrForbidden)
	err = bobAPIs.config.Delete(ctx, phone.ID)
	wantErr(t, "bob deletes his phone", err, pbxapi.ErrNotFound)
	_, err = bobAPIs.config.Put(ctx, pbxapi.Object{Kind: pbxapi.KindVoicemail, Name: "mine", Voicemail: &pbxapi.Voicemail{}})
	wantErr(t, "bob makes an object", err, pbxapi.ErrForbidden)
	_, err = bobAPIs.config.Check(ctx, "")
	wantErr(t, "bob checks the tenant", err, pbxapi.ErrForbidden)
}

func TestAssignments(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme"}))
	globex := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "globex", Name: "Globex"}))
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "alice", Role: pbxapi.RoleAdmin, Password: password}))
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "olga", Role: pbxapi.RoleOperator, Password: password}))
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "bob", Role: pbxapi.RoleUser, Password: password}))
	anonymous := must(connect(t, pbx.network, ""))
	as := func(login string) apis {
		signed := must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: login, Password: password}))
		return must(connect(t, pbx.network, signed.Token))
	}
	alice, olga, bob := as("alice@acme"), as("olga@acme"), as("bob@acme")
	must(alice.config.Put(ctx, pbxapi.Object{Kind: pbxapi.KindTrunk, Name: "carrier", ID: "trunk", Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkIP, Host: "sip.example.com"}}))
	must(alice.config.Put(ctx, pbxapi.Object{Kind: pbxapi.KindExtension, Name: "Bob", ID: "bob", Number: "202", Extension: &pbxapi.Extension{}}))
	did := pbxapi.Object{Kind: pbxapi.KindDID, Name: "main", ID: "main", Number: "+12125550101", DID: &pbxapi.DID{TrunkID: "trunk"}}
	desk := pbxapi.Object{Kind: pbxapi.KindDevice, Name: "desk", ID: "desk", Device: &pbxapi.Device{ExtensionID: "bob", MAC: "00:04:F2:AA:BB:CC"}}

	// nothing assigned: free numbers and MACs are not acme's either
	_, err := alice.config.Put(ctx, did)
	wantErr(t, "an unassigned DID", err, pbxapi.ErrForbidden)
	_, err = alice.config.Put(ctx, desk)
	wantErr(t, "an unassigned MAC", err, pbxapi.ErrForbidden)

	// only providers assign
	block := pbxapi.AssignInput{TenantID: acme.ID, Kind: pbxapi.AssignDID, Keys: []string{"+12125550100..1"}}
	_, err = alice.tenants.Assign(ctx, block)
	wantErr(t, "alice assigns", err, pbxapi.ErrForbidden)
	if got := must(local.tenants.Assign(ctx, block)); len(got) != 2 {
		t.Fatalf("assigned %+v", got)
	}
	must(local.tenants.Assign(ctx, pbxapi.AssignInput{TenantID: acme.ID, Kind: pbxapi.AssignMAC, Keys: []string{"00-04-f2-aa-bb-cc"}}))
	_, err = local.tenants.Assign(ctx, pbxapi.AssignInput{TenantID: globex.ID, Kind: pbxapi.AssignDID, Keys: []string{"+12125550100"}})
	wantErr(t, "acme's DID to globex", err, pbxapi.ErrExists)
	_, err = local.tenants.Assign(ctx, pbxapi.AssignInput{TenantID: acme.ID, Kind: pbxapi.AssignDID, Keys: []string{"212 555 0100"}})
	wantErr(t, "a number not in E.164", err, pbxapi.ErrInvalid)

	// now alice routes them
	must(alice.config.Put(ctx, did))
	must(alice.config.Put(ctx, desk))

	// acme's people see acme's, users none; globex's are not acme's to read
	if got := must(olga.tenants.Assignments(ctx, "")); len(got) != 3 {
		t.Fatalf("olga sees %+v", got)
	}
	_, err = alice.tenants.Assignments(ctx, globex.ID)
	wantErr(t, "alice reads globex's", err, pbxapi.ErrForbidden)
	_, err = bob.tenants.Assignments(ctx, "")
	wantErr(t, "bob reads acme's", err, pbxapi.ErrForbidden)

	// a provider's put assigns a free number on the way
	must(local.config.Put(ctx, pbxapi.Object{TenantID: globex.ID, Kind: pbxapi.KindTrunk, Name: "carrier", ID: "globex-trunk", Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkIP, Host: "sip.example.com"}}))
	must(local.config.Put(ctx, pbxapi.Object{TenantID: globex.ID, Kind: pbxapi.KindDID, Name: "main", Number: "+13105550100", DID: &pbxapi.DID{TrunkID: "globex-trunk"}}))
	if got := must(local.tenants.Assignments(ctx, globex.ID)); len(got) != 1 || got[0].Key != "+13105550100" {
		t.Fatalf("globex's %+v", got)
	}
	if got := must(local.tenants.Assignments(ctx, "")); len(got) != 4 {
		t.Fatalf("every tenant's %+v", got)
	}

	// taken back only once let go of
	in := pbxapi.AssignInput{Kind: pbxapi.AssignDID, Keys: []string{"+12125550101"}}
	err = alice.tenants.Unassign(ctx, in)
	wantErr(t, "alice unassigns", err, pbxapi.ErrForbidden)
	err = local.tenants.Unassign(ctx, in)
	wantErr(t, "unassigning a DID in use", err, pbxapi.ErrInUse)
	if err := alice.config.Delete(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if err := local.tenants.Unassign(ctx, in); err != nil {
		t.Fatal(err)
	}
	_, err = alice.config.Put(ctx, did)
	wantErr(t, "a DID taken back", err, pbxapi.ErrForbidden)
	entries := must(local.audit.List(ctx, pbxapi.AuditQuery{TenantID: acme.ID}))
	actions := []string{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Action, "tenant.") {
			actions = append(actions, entry.Action+" "+entry.Detail)
		}
	}
	if strings.Join(actions, "; ") != "tenant.unassign did +12125550101; tenant.assign mac 0004f2aabbcc; tenant.assign did +12125550100, +12125550101; tenant.create acme" {
		t.Fatalf("audit %q", actions)
	}
}
