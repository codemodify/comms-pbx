package service

import (
	"context"
	"errors"
	"time"

	"github.com/codemodify/comms-pbx/internal/cdr"
	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/pbxapi"
)

// Engine is the call engine for one real call (internal/sipserver's
// Calls): the tenant's graph as it stands, the HTTP lookups' service, the
// clock, and the call's record (CDR and CEL) as its observer, which tells
// the UIs of the call once kept. The SIP side gives it the dialer, the
// bridger and voicemail. It completes call from the graph first: the
// calling extension, which call names by its ID alone, and its number as
// the caller's.
func (thisRef *Service) Engine(ctx context.Context, call *engine.Call, direction string) (*engine.Engine, error) {
	tenant, err := thisRef.store.Tenant(ctx, call.TenantID)
	if err != nil {
		return nil, err
	}
	if tenant.Disabled {
		return nil, pbxapi.ErrForbidden
	}
	objects, err := thisRef.store.Objects(ctx, call.TenantID, "")
	if err != nil {
		return nil, err
	}
	graph := model.NewGraph(objects)
	if call.Extension != nil {
		extension, ok := graph.ByID[call.Extension.ID]
		if !ok || extension.Kind != pbxapi.KindExtension {
			return nil, pbxapi.ErrNotFound
		}
		call.Extension = &extension
		if call.From == "" {
			call.From = extension.Number
		}
	}
	recorder := cdr.New(thisRef.store, *call, direction)
	return &engine.Engine{
		Graph:    graph,
		Lookup:   thisRef.lookups,
		Programs: noPrograms{},
		Clock:    clock(thisRef.now),
		Observer: recorded{Recorder: recorder, kept: func() {
			thisRef.changed(context.Background(), pbxapi.Change{Kind: "call", ID: recorder.ID(), TenantID: call.TenantID, Op: "created"})
		}},
	}, nil
}

// recorded is a call's record that tells the UIs once kept.
type recorded struct {
	*cdr.Recorder
	kept func()
}

func (thisRef recorded) Hangup() {
	thisRef.Recorder.Hangup()
	thisRef.kept()
}

type clock func() time.Time

func (thisRef clock) Now() time.Time { return thisRef() }

// noPrograms stands for the program nodes' service until the call-control
// API is (design D12's milestone 5): a program node takes its OnError.
type noPrograms struct{}

func (noPrograms) Run(context.Context, pbxapi.Object, engine.Channel, engine.Call) (string, error) {
	return "", errors.New("programs are not connected yet (the call-control API)")
}

// Mailbox is an extension's voicemail box (internal/sipserver's Calls).
func (thisRef *Service) Mailbox(ctx context.Context, tenantID, extensionID string) (pbxapi.Object, error) {
	extension, err := thisRef.store.Object(ctx, extensionID)
	if err != nil {
		return pbxapi.Object{}, err
	}
	if extension.TenantID != tenantID || extension.Kind != pbxapi.KindExtension || extension.Extension.VoicemailID == "" {
		return pbxapi.Object{}, pbxapi.ErrNotFound
	}
	box, err := thisRef.store.Object(ctx, extension.Extension.VoicemailID)
	if err != nil || box.Kind != pbxapi.KindVoicemail || box.Disabled {
		return pbxapi.Object{}, pbxapi.ErrNotFound
	}
	return box, nil
}
