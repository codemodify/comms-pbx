package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/cdr"
	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/pbxapi"
)

// phones answer when answer says so; the conversation ends at once.
type phones struct{ answer bool }

type silentLeg struct{}

func (silentLeg) Answer(context.Context) error                                { return nil }
func (silentLeg) Play(context.Context, pbxapi.Object, bool) (string, error)   { return "", nil }
func (silentLeg) Collect(context.Context, int, time.Duration) (string, error) { return "", nil }
func (silentLeg) Hangup(string)                                               {}
func (thisRef phones) Ring(context.Context, engine.Call, []engine.Target, time.Duration) (engine.Channel, error) {
	if thisRef.answer {
		return silentLeg{}, nil
	}
	return nil, engine.ErrNoAnswer
}
func (phones) Bridge(context.Context, engine.Channel, engine.Channel) error { return nil }
func (phones) Lookup(context.Context, pbxapi.Object, engine.Call) (string, error) {
	return "", engine.ErrUnknown
}
func (phones) Run(context.Context, pbxapi.Object, engine.Channel, engine.Call) (string, error) {
	return "", engine.ErrUnknown
}
func (phones) Leave(context.Context, pbxapi.Object, engine.Channel, engine.Call) error { return nil }
func (phones) Now() time.Time                                                          { return time.Now() }

func TestCallsAreRecorded(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme"}))
	bob := must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "bob", Role: pbxapi.RoleUser, Password: password}))
	objects := must(local.config.PutMany(ctx, []pbxapi.Object{
		{ID: "alice", TenantID: acme.ID, Kind: pbxapi.KindExtension, Name: "Alice", Number: "201", Extension: &pbxapi.Extension{OnNoAnswer: &pbxapi.Destination{Kind: pbxapi.DestHangup}}},
		{ID: "bob", TenantID: acme.ID, Kind: pbxapi.KindExtension, Name: "Bob", Number: "202", Extension: &pbxapi.Extension{UserID: bob.ID}},
	}))
	g := model.NewGraph(objects)
	run := func(from, to string, answer bool) string {
		alice := g.ByID["alice"]
		call := engine.Call{TenantID: acme.ID, From: from, To: to, Extension: &alice}
		recorder := cdr.New(db, call, "internal")
		p := phones{answer: answer}
		e := &engine.Engine{Graph: g, Dialer: p, Bridger: p, Lookup: p, Programs: p, Voicemail: p, Clock: p, Observer: recorder}
		e.Internal(ctx, silentLeg{}, call)
		return recorder.ID()
	}
	answered := run("201", "202", true) // alice calls bob, who answers
	run("201", "201", false)            // alice calls herself, nobody answers

	// the admin's view: both, newest first, with their steps
	calls := must(local.calls.List(ctx, pbxapi.CallQuery{TenantID: acme.ID}))
	if len(calls) != 2 || calls[1].ID != answered {
		t.Fatalf("calls %+v", calls)
	}
	call := must(local.calls.Get(ctx, answered))
	if call.End != "answered" || call.AnsweredBy != "bob" || call.Answered.IsZero() || call.Ended.Before(call.Started) || len(call.Events) < 3 {
		t.Fatalf("the answered call %+v", call)
	}

	// bob sees the call he answered, not alice's call to herself
	anonymous := must(connect(t, pbx.network, ""))
	bobAPIs := must(connect(t, pbx.network, must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "bob@acme", Password: password})).Token))
	mine := must(bobAPIs.calls.List(ctx, pbxapi.CallQuery{}))
	if len(mine) != 1 || mine[0].ID != answered {
		t.Fatalf("bob's calls %+v", mine)
	}
	_, err := bobAPIs.calls.Get(ctx, calls[0].ID)
	wantErr(t, "bob reads alice's call to herself", err, pbxapi.ErrNotFound)
	_, err = bobAPIs.calls.List(ctx, pbxapi.CallQuery{ExtensionID: "alice"})
	wantErr(t, "bob lists alice's calls", err, pbxapi.ErrForbidden)
}
