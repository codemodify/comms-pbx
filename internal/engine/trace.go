package engine

import (
	"context"
	"time"

	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/pbxapi"
)

// Trace runs the call in, as the engine would, on simulated legs: rung
// phones answer when in.Answer says so, callers press in.Digits at menus
// in order, time conditions read in.At, HTTP lookups and programs cannot
// be known (the first follows its default, the second ends the trace).
func Trace(g *model.Graph, in pbxapi.TraceInput) pbxapi.Trace {
	at := in.At
	if at.IsZero() {
		at = time.Now()
	}
	trace := &tracer{}
	leg := &simulated{digits: in.Digits}
	e := &Engine{Graph: g, Dialer: simulatedDialer{g: g, answer: in.Answer}, Bridger: simulatedBridger{},
		Lookup: unknown{}, Programs: unknown{}, Voicemail: unknown{}, Clock: fixedClock(at), Observer: trace,
		Shuffle: func(int, func(i, j int)) {}}
	call := Call{TenantID: in.TenantID, From: in.From, To: in.To}
	if in.ExtensionID != "" {
		if extension, ok := g.ByID[in.ExtensionID]; ok {
			call.Extension = &extension
		}
		e.Internal(context.Background(), leg, call)
	} else {
		e.Inbound(context.Background(), leg, call)
	}
	if trace.trace.End == "" {
		trace.End("error", "the call did not end")
	}
	return trace.trace
}

// tracer keeps the steps.
type tracer struct{ trace pbxapi.Trace }

func (thisRef *tracer) Step(o pbxapi.Object, kind, detail string) {
	thisRef.trace.Steps = append(thisRef.trace.Steps, pbxapi.TraceStep{ObjectID: o.ID, Kind: kind, Name: o.Name, Detail: detail})
}

func (*tracer) Answered(*pbxapi.Object) {}
func (*tracer) Hangup()                 {}

func (thisRef *tracer) End(how, detail string) {
	thisRef.trace.Steps = append(thisRef.trace.Steps, pbxapi.TraceStep{Kind: "end", Detail: detail})
	thisRef.trace.End = how
}

// simulated is a caller pressing digits, one entry of digits at each menu.
type simulated struct {
	digits []string
	next   int
}

func (*simulated) Answer(context.Context) error { return nil }

func (*simulated) Play(context.Context, pbxapi.Object, bool) (string, error) { return "", nil }

func (thisRef *simulated) Collect(context.Context, int, time.Duration) (string, error) {
	if thisRef.next >= len(thisRef.digits) {
		return "", nil
	}
	thisRef.next++
	return thisRef.digits[thisRef.next-1], nil
}

func (*simulated) Hangup(string) {}

// simulatedDialer rings: an extension rings when it has a device, and
// answers when the trace says phones answer; a trunk's far end always
// takes a call dialled out (what happens beyond is not the PBX's).
type simulatedDialer struct {
	g      *model.Graph
	answer bool
}

func (thisRef simulatedDialer) Ring(_ context.Context, _ Call, targets []Target, timeout time.Duration) (Channel, error) {
	ringing := false
	for _, target := range targets {
		switch {
		case target.Trunk != nil && timeout == 0:
			return &simulated{}, nil
		case target.Trunk != nil:
			ringing = true
		case target.Extension != nil && len(thisRef.g.Devices[target.Extension.ID]) > 0:
			ringing = true
		}
	}
	switch {
	case !ringing:
		return nil, ErrUnavailable
	case thisRef.answer:
		return &simulated{}, nil
	}
	return nil, ErrNoAnswer
}

type simulatedBridger struct{}

func (simulatedBridger) Bridge(context.Context, Channel, Channel) error { return nil }

// unknown stands for the services a trace cannot run.
type unknown struct{}

func (unknown) Lookup(context.Context, pbxapi.Object, Call) (string, error) { return "", ErrUnknown }

func (unknown) Run(context.Context, pbxapi.Object, Channel, Call) (string, error) {
	return "", ErrUnknown
}

func (unknown) Leave(context.Context, pbxapi.Object, Channel, Call) error { return nil }

type fixedClock time.Time

func (thisRef fixedClock) Now() time.Time { return time.Time(thisRef) }
