package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/pbxapi"
)

func TestEngine(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme"}))
	alice := must(local.config.Put(ctx, pbxapi.Object{TenantID: acme.ID, Kind: pbxapi.KindExtension, Name: "Alice", Number: "201", Extension: &pbxapi.Extension{}}))

	call := engine.Call{TenantID: acme.ID, To: "202", Extension: &pbxapi.Object{ID: alice.ID}}
	e, err := svc.Engine(ctx, &call, "internal")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.Graph.Dial["201"]; !ok || e.Lookup == nil || e.Programs == nil || e.Clock == nil {
		t.Fatalf("the engine: %+v", e)
	}
	if call.From != "201" || call.Extension.Name != "Alice" {
		t.Fatalf("the call completed: %+v", call)
	}
	if _, err := e.Programs.Run(ctx, pbxapi.Object{}, nil, call); err == nil {
		t.Fatal("a program ran without the call-control API")
	}
	// the call's record kept when the caller hangs up
	e.Observer.Step(alice, pbxapi.KindExtension, "201 dials 202")
	e.Observer.End("error", "nobody has 202")
	e.Observer.Hangup()
	records := must(local.calls.List(ctx, pbxapi.CallQuery{TenantID: acme.ID}))
	if len(records) != 1 || records[0].Direction != "internal" || records[0].End != "error" || records[0].From != "201" || records[0].ExtensionID != alice.ID {
		t.Fatalf("the records: %+v", records)
	}
	if record := must(local.calls.Get(ctx, records[0].ID)); len(record.Events) != 2 {
		t.Fatalf("the call's steps: %+v", record.Events)
	}

	acme.Disabled = true
	must(local.tenants.Update(ctx, acme))
	if _, err := svc.Engine(ctx, &engine.Call{TenantID: acme.ID, To: "202"}, "internal"); !errors.Is(err, pbxapi.ErrForbidden) {
		t.Fatalf("a disabled tenant's call: %v", err)
	}
}
