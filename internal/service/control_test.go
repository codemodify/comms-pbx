package service_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/pbxapi"
	client "goframework.io/app-plugin/client"
)

// caller is a call's leg as a program sees it act.
type caller struct {
	mutex    sync.Mutex
	answered bool
	played   []string
	digits   string
	hungUp   bool
}

func (thisRef *caller) Answer(context.Context) error {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	thisRef.answered = true
	return nil
}
func (thisRef *caller) Play(_ context.Context, prompt pbxapi.Object, _ bool) (string, error) {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	thisRef.played = append(thisRef.played, prompt.Name)
	return "", nil
}
func (thisRef *caller) Collect(context.Context, int, time.Duration) (string, error) {
	return thisRef.digits, nil
}
func (thisRef *caller) Hangup(string) {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	thisRef.hungUp = true
}

func TestControl(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme"}))
	globex := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "globex", Name: "Globex"}))
	hang := pbxapi.Destination{Kind: pbxapi.DestHangup}
	objects := must(local.config.PutMany(ctx, []pbxapi.Object{
		{ID: "hello", TenantID: acme.ID, Kind: pbxapi.KindPrompt, Name: "Hello", Prompt: &pbxapi.Prompt{Text: "Hello"}},
		{ID: "bot", TenantID: acme.ID, Kind: pbxapi.KindProgram, Name: "Bot", Program: &pbxapi.Program{Program: "agent", Params: map[string]string{"model": "small"},
			TimeoutSeconds: 5, Results: []pbxapi.LookupResult{{Value: "human", Destination: hang}}, OnReturn: hang, OnError: hang}},
	}))
	node := objects[1]
	globexPrompt := must(local.config.Put(ctx, pbxapi.Object{TenantID: globex.ID, Kind: pbxapi.KindPrompt, Name: "Theirs", Prompt: &pbxapi.Prompt{Text: "x"}}))
	call := engine.Call{TenantID: acme.ID, From: "+13105550000", To: "+12125550100"}
	run := func(leg engine.Channel) (string, error) {
		e, err := svc.Engine(ctx, &call, "inbound")
		if err != nil {
			t.Fatal(err)
		}
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return e.Programs.Run(runCtx, node, leg, call)
	}

	// nobody serves "agent" yet
	if _, err := run(&caller{}); err == nil || !strings.Contains(err.Error(), "no program") {
		t.Fatalf("no program: %v", err)
	}

	// the program: answers, greets, asks, returns what was pressed
	offers := make(chan pbxapi.CallOffer, 4)
	program := must(connect(t, pbx.socket, "", client.OnEvent(pbxapi.OfferedEvent, func(_ context.Context, offer pbxapi.CallOffer) { offers <- offer })))
	if err := program.control.Serve(ctx, pbxapi.ServeInput{TenantID: acme.ID, Program: "agent"}); err != nil {
		t.Fatal(err)
	}
	drive := func(do func(offer pbxapi.CallOffer)) {
		go func() {
			select {
			case offer := <-offers:
				do(offer)
			case <-time.After(5 * time.Second):
				t.Error("no offer")
			}
		}()
	}
	leg := &caller{digits: "0"}
	drive(func(offer pbxapi.CallOffer) {
		if offer.NodeID != node.ID || offer.From != call.From || offer.Params["model"] != "small" {
			t.Errorf("the offer: %+v", offer)
		}
		// another client cannot drive it
		if err := local.control.Answer(ctx, offer.CallID); !errors.Is(err, pbxapi.ErrNotFound) {
			t.Errorf("a stranger answered: %v", err)
		}
		// nor play another tenant's prompt
		if _, err := program.control.Play(ctx, pbxapi.PlayInput{CallID: offer.CallID, PromptID: globexPrompt.ID}); !errors.Is(err, pbxapi.ErrNotFound) {
			t.Errorf("globex's prompt: %v", err)
		}
		must0(t, program.control.Answer(ctx, offer.CallID))
		must(program.control.Play(ctx, pbxapi.PlayInput{CallID: offer.CallID, PromptID: "hello"}))
		if digits := must(program.control.Collect(ctx, pbxapi.CollectInput{CallID: offer.CallID, Max: 1})); digits == "0" {
			must0(t, program.control.Return(ctx, pbxapi.ReturnInput{CallID: offer.CallID, Result: "human"}))
		}
	})
	if result, err := run(leg); err != nil || result != "human" || !leg.answered || len(leg.played) != 1 || leg.played[0] != "Hello" {
		t.Fatalf("the program's call: %q, %v, %+v", result, err, leg)
	}

	// a transfer
	drive(func(offer pbxapi.CallOffer) {
		must0(t, program.control.Transfer(ctx, pbxapi.TransferInput{CallID: offer.CallID, Number: "202"}))
	})
	var transfer engine.Transfer
	if _, err := run(&caller{}); !errors.As(err, &transfer) || transfer.Number != "202" {
		t.Fatalf("a transfer: %v", err)
	}
	// a hangup
	leg = &caller{}
	drive(func(offer pbxapi.CallOffer) { must0(t, program.control.Hangup(ctx, offer.CallID)) })
	if _, err := run(leg); !errors.Is(err, engine.ErrUnknown) || !leg.hungUp {
		t.Fatalf("a hangup: %v, hung up %v", err, leg.hungUp)
	}
	// the program gone mid-call: the node's OnError
	drive(func(offer pbxapi.CallOffer) { program.connection.Close() })
	if _, err := run(&caller{}); err == nil || !strings.Contains(err.Error(), "disconnected") {
		t.Fatalf("a program gone: %v", err)
	}
	// and no longer served
	if _, err := run(&caller{}); err == nil || !strings.Contains(err.Error(), "no program") {
		t.Fatalf("after it left: %v", err)
	}
}

func must0(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Error(err)
	}
}
