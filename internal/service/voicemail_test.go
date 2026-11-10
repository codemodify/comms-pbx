package service_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/mailbox"
	"github.com/codemodify/comms-pbx/pbxapi"
)

func TestVoicemailMessages(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme"}))
	globex := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "globex", Name: "Globex"}))
	bob := must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "bob", Role: pbxapi.RoleUser, Password: password}))
	must(local.config.PutMany(ctx, []pbxapi.Object{
		{ID: "vm-bob", TenantID: acme.ID, Kind: pbxapi.KindVoicemail, Name: "Bob's", Voicemail: &pbxapi.Voicemail{}},
		{ID: "vm-desk", TenantID: acme.ID, Kind: pbxapi.KindVoicemail, Name: "Front desk", Voicemail: &pbxapi.Voicemail{}},
		{ID: "bob", TenantID: acme.ID, Kind: pbxapi.KindExtension, Name: "Bob", Number: "202", Extension: &pbxapi.Extension{UserID: bob.ID, VoicemailID: "vm-bob"}},
	}))
	store := mailbox.Store{Folder: telephony.Voicemail}
	leave := func(box, from string, at time.Time) {
		folder := store.Box(acme.ID, box)
		os.MkdirAll(folder, 0o700)
		os.WriteFile(filepath.Join(folder, mailbox.Name(at, from)), append(make([]byte, 44), make([]byte, 3*16000)...), 0o600)
	}
	at := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	leave("vm-bob", "+13105550000", at)
	leave("vm-bob", "201", at.Add(time.Minute))
	leave("vm-desk", "+14155550000", at)

	// staff see every box; bob his own
	if all := must(local.calls.Messages(ctx, pbxapi.MessageQuery{TenantID: acme.ID})); len(all) != 3 {
		t.Fatalf("staff: %+v", all)
	}
	anonymous := must(connect(t, pbx.network, ""))
	bobAPIs := must(connect(t, pbx.network, must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "bob@acme", Password: password})).Token))
	mine := must(bobAPIs.calls.Messages(ctx, pbxapi.MessageQuery{}))
	if len(mine) != 2 || mine[0].From != "+13105550000" || !mine[0].New || mine[0].Seconds != 3 || mine[0].BoxID != "vm-bob" {
		t.Fatalf("bob's: %+v", mine)
	}
	if _, err := bobAPIs.calls.Messages(ctx, pbxapi.MessageQuery{BoxID: "vm-desk"}); !errors.Is(err, pbxapi.ErrNotFound) {
		t.Fatalf("bob reading the front desk's box: %v", err)
	}
	desk := must(local.calls.Messages(ctx, pbxapi.MessageQuery{TenantID: acme.ID, BoxID: "vm-desk"}))
	if _, err := bobAPIs.calls.Recording(ctx, pbxapi.MessageRef{BoxID: "vm-desk", ID: desk[0].ID}); !errors.Is(err, pbxapi.ErrNotFound) {
		t.Fatalf("bob playing the front desk's message: %v", err)
	}
	if _, err := bobAPIs.calls.Messages(ctx, pbxapi.MessageQuery{TenantID: globex.ID}); !errors.Is(err, pbxapi.ErrForbidden) {
		t.Fatalf("bob reading globex's: %v", err)
	}
	// a path for an ID is no message
	if _, err := bobAPIs.calls.Recording(ctx, pbxapi.MessageRef{BoxID: "vm-bob", ID: "../vm-desk/" + desk[0].ID}); !errors.Is(err, pbxapi.ErrNotFound) {
		t.Fatalf("a path: %v", err)
	}

	// played: heard
	ref := pbxapi.MessageRef{BoxID: "vm-bob", ID: mine[0].ID}
	if data := must(bobAPIs.calls.Recording(ctx, ref)); len(data) != 44+3*16000 {
		t.Fatalf("the recording: %d bytes", len(data))
	}
	mine = must(bobAPIs.calls.Messages(ctx, pbxapi.MessageQuery{}))
	if mine[0].ID != "20261109T100100.000Z-201.wav" || !mine[0].New || mine[1].New {
		t.Fatalf("after playing: %+v", mine)
	}
	if err := bobAPIs.calls.Heard(ctx, pbxapi.MessageRef{BoxID: "vm-bob", ID: mine[0].ID}); err != nil {
		t.Fatal(err)
	}
	if err := bobAPIs.calls.DeleteMessage(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if mine := must(bobAPIs.calls.Messages(ctx, pbxapi.MessageQuery{})); len(mine) != 1 || mine[0].New {
		t.Fatalf("after deleting: %+v", mine)
	}
	if err := bobAPIs.calls.DeleteMessage(ctx, ref); !errors.Is(err, pbxapi.ErrNotFound) {
		t.Fatalf("deleted twice: %v", err)
	}
}
