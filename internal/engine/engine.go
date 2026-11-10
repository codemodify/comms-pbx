// Package engine is pbxd's call engine (design D4, D14): it takes a call
// through a tenant's call flow, node by node, driving call legs through
// interfaces. SIP and WebRTC legs implement them once goframework.io's
// networking modules land; Trace implements them with simulated legs, so
// that what a trace says is what a call does.
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/pbxapi"
)

// What ringing can end in, besides an answer.
var (
	ErrNoAnswer    = errors.New("no answer")
	ErrBusy        = errors.New("busy")
	ErrUnavailable = errors.New("unavailable")
	// ErrUnknown is a service that cannot say (a trace's HTTP lookup or
	// program): the engine takes the default path, or ends there.
	ErrUnknown = errors.New("not known")
)

// Channel is a call leg the engine drives: the caller's, or one it rang.
type Channel interface {
	// Answer answers the leg (200 OK), if it is not answered yet.
	Answer(ctx context.Context) error
	// Play plays prompt to the leg; interruptible, the first digit
	// pressed stops it and is returned.
	Play(ctx context.Context, prompt pbxapi.Object, interruptible bool) (digit string, err error)
	// Collect gathers up to max digits, until timeout passes without one;
	// "" for none.
	Collect(ctx context.Context, max int, timeout time.Duration) (string, error)
	// Hangup ends the leg.
	Hangup(cause string)
}

// Target is something to ring: an extension's devices, or an outside
// number through a trunk.
type Target struct {
	Extension *pbxapi.Object
	Trunk     *pbxapi.Object
	Number    string // as the trunk wants it
}

// Dialer rings targets, all at once: the first to answer is returned, the
// others stop; ErrNoAnswer when none does within timeout, ErrBusy when
// all are busy, ErrUnavailable when none can ring at all (no device
// registered).
type Dialer interface {
	Ring(ctx context.Context, call Call, targets []Target, timeout time.Duration) (Channel, error)
}

// Bridger joins two legs until one hangs up.
type Bridger interface {
	Bridge(ctx context.Context, a, b Channel) error
}

// Transfer is a program sending its call to a number (an extension's, a
// ring group's, or one outside through the outbound routes, as the PBX
// itself dials: without a class of service).
type Transfer struct{ Number string }

func (thisRef Transfer) Error() string { return "transferred to " + thisRef.Number }

// Lookup asks an HTTP lookup node's URL where the call goes: the answer's
// result, or ErrUnknown.
type Lookup interface {
	Lookup(ctx context.Context, node pbxapi.Object, call Call) (string, error)
}

// Programs hands a call to a program node's program, which returns a
// result when it gives the call back; ErrUnknown when it keeps it (it hung
// up); a Transfer when it sends the call to a number.
type Programs interface {
	Run(ctx context.Context, node pbxapi.Object, leg Channel, call Call) (string, error)
}

// Voicemail takes a message for box.
type Voicemail interface {
	Leave(ctx context.Context, box pbxapi.Object, leg Channel, call Call) error
}

// Observer is told each step of a call and how it ended: a trace's steps,
// a real call's event log (CEL) and its record (CDR).
type Observer interface {
	Step(object pbxapi.Object, kind, detail string)
	// End is how the call's walk through the graph ended.
	End(how, detail string)
	// Answered is told the extension that answered (nil: someone outside,
	// or a ring group's member the dialer does not name).
	Answered(by *pbxapi.Object)
	// Hangup is told when the caller's leg is done: after the
	// conversation, or at once when the call ended without one.
	Hangup()
}

// Clock tells the time time conditions read.
type Clock interface{ Now() time.Time }

// Call is what the engine knows of a call.
type Call struct {
	TenantID string
	From     string // the caller's number
	To       string // the number called: a DID, or what an extension dialled
	// Extension is the calling extension, for calls from inside.
	Extension *pbxapi.Object
}

// Engine runs calls through a tenant's graph.
type Engine struct {
	Graph     *model.Graph
	Dialer    Dialer
	Bridger   Bridger
	Lookup    Lookup
	Programs  Programs
	Voicemail Voicemail
	Clock     Clock
	Observer  Observer
	// Shuffle orders a random ring group's members; rand's when nil.
	Shuffle func(n int, swap func(i, j int))
}

// run is one call's walk.
type run struct {
	e      *Engine
	ctx    context.Context
	leg    Channel
	call   Call
	ended  bool
	visits map[string]int
	// forwarder is the extension whose forward the call follows: a forward
	// out dials under its class of service, so a user's own forward cannot
	// reach what their class of service forbids.
	forwarder *pbxapi.Object
	// cause is why a hangup ends the call when it was not the caller's
	// choice: "busy" after a busy extension with nowhere else to go.
	cause string
}

func (thisRef *Engine) start(ctx context.Context, leg Channel, call Call) *run {
	return &run{e: thisRef, ctx: ctx, leg: leg, call: call, visits: map[string]int{}}
}

func (thisRef *run) step(o pbxapi.Object, kind, detail string, args ...any) {
	thisRef.e.Observer.Step(o, kind, fmt.Sprintf(detail, args...))
}

func (thisRef *run) end(how, detail string, args ...any) {
	if !thisRef.ended {
		thisRef.ended = true
		thisRef.e.Observer.End(how, fmt.Sprintf(detail, args...))
	}
}

// Inbound takes a call from outside to a DID through the inbound routes.
func (thisRef *Engine) Inbound(ctx context.Context, leg Channel, call Call) {
	r := thisRef.start(ctx, leg, call)
	defer thisRef.Observer.Hangup()
	g := thisRef.Graph
	did, ok := g.DIDs[call.To]
	if !ok {
		r.end("error", "%s is none of the tenant's DIDs", call.To)
		leg.Hangup("not found")
		return
	}
	if did.Disabled {
		r.end("error", "DID %s is disabled", did.Number)
		leg.Hangup("not found")
		return
	}
	r.step(did, pbxapi.KindDID, "a call from %s to %s", cmp.Or(call.From, "an unknown caller"), did.Number)
	var best *pbxapi.Object
	score := -1
	for i, route := range g.Inbound {
		if route.Disabled || (route.Inbound.DIDID != "" && route.Inbound.DIDID != did.ID) {
			continue
		}
		if route.Inbound.CallerPattern != "" && !model.MatchCaller(route.Inbound.CallerPattern, call.From) {
			continue
		}
		s := 0
		if route.Inbound.DIDID != "" {
			s += 2
		}
		if route.Inbound.CallerPattern != "" {
			s++
		}
		if s > score {
			best, score = &g.Inbound[i], s
		}
	}
	if best == nil {
		r.end("error", "no inbound route takes it: refused")
		leg.Hangup("not found")
		return
	}
	detail := "matches"
	if best.Inbound.CallerPattern != "" {
		detail += " callers " + best.Inbound.CallerPattern
	}
	if best.Inbound.CallerIDPrefix != "" {
		detail += fmt.Sprintf(", caller ID prefixed %q", best.Inbound.CallerIDPrefix)
	}
	r.step(*best, pbxapi.KindInbound, "%s", detail)
	r.follow(best.Inbound.Destination)
}

// Internal takes a call an extension dialled: an internal number, or out
// through the outbound routes, as its class of service allows.
func (thisRef *Engine) Internal(ctx context.Context, leg Channel, call Call) {
	r := thisRef.start(ctx, leg, call)
	defer thisRef.Observer.Hangup()
	from := call.Extension
	if from == nil || from.Kind != pbxapi.KindExtension {
		r.end("error", "the calling extension is not there")
		leg.Hangup("forbidden")
		return
	}
	r.step(*from, pbxapi.KindExtension, "%s dials %s", from.Number, call.To)
	if target, ok := thisRef.Graph.Dial[call.To]; ok {
		r.follow(pbxapi.Destination{Kind: target.Kind, ID: target.ID})
		return
	}
	r.dialOut(call.To, from)
}

// follow goes from d until the call ends.
func (thisRef *run) follow(d pbxapi.Destination) {
	for steps := 0; steps < 100 && !thisRef.ended; steps++ {
		if thisRef.ctx.Err() != nil {
			thisRef.end("hangup", "the caller hung up")
			return
		}
		switch d.Kind {
		case pbxapi.DestHangup:
			thisRef.end("hangup", "hung up")
			thisRef.leg.Hangup(cmp.Or(thisRef.cause, "normal"))
			return
		case pbxapi.DestExternal:
			if target, ok := thisRef.e.Graph.Dial[d.Number]; ok {
				d = pbxapi.Destination{Kind: target.Kind, ID: target.ID}
				continue
			}
			thisRef.dialOut(d.Number, thisRef.forwarder)
			return
		}
		thisRef.forwarder = nil
		o, ok := thisRef.e.Graph.ByID[d.ID]
		if !ok {
			thisRef.end("error", "%s %s is not there", d.Kind, d.ID)
			thisRef.leg.Hangup("failure")
			return
		}
		thisRef.visits[o.ID]++
		if thisRef.visits[o.ID] > 5 && !model.Waits(o.Kind) || thisRef.visits[o.ID] > 20 {
			thisRef.end("loop", "the call goes round %s %q again and again", o.Kind, o.Name)
			thisRef.leg.Hangup("failure")
			return
		}
		if o.Disabled {
			thisRef.step(o, o.Kind, "is disabled")
			thisRef.end("error", "the call fails")
			thisRef.leg.Hangup("failure")
			return
		}
		next, done := thisRef.at(o)
		if done {
			return
		}
		d = next
	}
	if !thisRef.ended {
		thisRef.end("loop", "the call takes more than 100 steps")
		thisRef.leg.Hangup("failure")
	}
}

// at is what happens at o: where the call goes next, or that it ended.
func (thisRef *run) at(o pbxapi.Object) (pbxapi.Destination, bool) {
	switch o.Kind {
	case pbxapi.KindExtension:
		return thisRef.extension(o)
	case pbxapi.KindRingGroup:
		return thisRef.ringGroup(o)
	case pbxapi.KindIVR:
		return thisRef.ivr(o)
	case pbxapi.KindTimeCondition:
		return thisRef.timeCondition(o)
	case pbxapi.KindAnnouncement:
		prompt := thisRef.e.Graph.ByID[o.Announcement.PromptID]
		thisRef.step(o, o.Kind, "plays %q", prompt.Name)
		thisRef.leg.Answer(thisRef.ctx)
		if _, err := thisRef.leg.Play(thisRef.ctx, prompt, o.Announcement.AllowSkip); err != nil {
			thisRef.end("hangup", "the caller hung up")
			return pbxapi.Destination{}, true
		}
		return o.Announcement.Then, false
	case pbxapi.KindVoicemail:
		thisRef.step(o, o.Kind, "takes a message")
		thisRef.leg.Answer(thisRef.ctx)
		if err := thisRef.e.Voicemail.Leave(thisRef.ctx, o, thisRef.leg, thisRef.call); err != nil {
			thisRef.end("error", "voicemail failed: %v", err)
		} else {
			thisRef.end("voicemail", "the caller leaves a message in %q", o.Name)
		}
		thisRef.leg.Hangup("normal")
		return pbxapi.Destination{}, true
	case pbxapi.KindHTTPLookup:
		l := o.HTTPLookup
		ctx, cancel := context.WithTimeout(thisRef.ctx, time.Duration(l.TimeoutSeconds)*time.Second)
		result, err := thisRef.e.Lookup.Lookup(ctx, o, thisRef.call)
		cancel()
		switch {
		case errors.Is(err, ErrUnknown):
			thisRef.step(o, o.Kind, "asks %s; a trace cannot know the answer, so it follows the default", l.URL)
			return l.Default, false
		case err != nil:
			thisRef.step(o, o.Kind, "asks %s: %v", l.URL, err)
			return l.OnError, false
		}
		for _, r := range l.Results {
			if r.Value == result {
				thisRef.step(o, o.Kind, "asks %s: %q", l.URL, result)
				return r.Destination, false
			}
		}
		thisRef.step(o, o.Kind, "asks %s: %q, which no result names", l.URL, result)
		return l.Default, false
	case pbxapi.KindProgram:
		p := o.Program
		thisRef.step(o, o.Kind, "hands the call to program %q", p.Program)
		ctx, cancel := context.WithTimeout(thisRef.ctx, time.Duration(p.TimeoutSeconds)*time.Second)
		result, err := thisRef.e.Programs.Run(ctx, o, thisRef.leg, thisRef.call)
		cancel()
		var transfer Transfer
		switch {
		case errors.As(err, &transfer):
			thisRef.step(o, o.Kind, "program %q sends the call to %s", p.Program, transfer.Number)
			return pbxapi.Destination{Kind: pbxapi.DestExternal, Number: transfer.Number}, false
		case errors.Is(err, ErrUnknown):
			thisRef.end("program", "the program drives the call from here")
			return pbxapi.Destination{}, true
		case err != nil:
			thisRef.step(o, o.Kind, "program %q failed: %v", p.Program, err)
			return p.OnError, false
		}
		for _, r := range p.Results {
			if r.Value == result {
				return r.Destination, false
			}
		}
		return p.OnReturn, false
	}
	thisRef.end("error", "%s %q takes no calls", o.Kind, o.Name)
	thisRef.leg.Hangup("failure")
	return pbxapi.Destination{}, true
}

func (thisRef *run) extension(o pbxapi.Object) (pbxapi.Destination, bool) {
	e := o.Extension
	voicemail := pbxapi.Destination{Kind: pbxapi.DestHangup}
	if e.VoicemailID != "" {
		voicemail = pbxapi.Destination{Kind: pbxapi.KindVoicemail, ID: e.VoicemailID}
	}
	or := func(d *pbxapi.Destination) pbxapi.Destination {
		if d != nil {
			return *d
		}
		return voicemail
	}
	forward := func(number string) pbxapi.Destination {
		thisRef.forwarder = &o
		return pbxapi.Destination{Kind: pbxapi.DestExternal, Number: number}
	}
	busy := func() pbxapi.Destination {
		if e.ForwardBusy != "" {
			thisRef.step(o, o.Kind, "busy: forwarded to %s", e.ForwardBusy)
			return forward(e.ForwardBusy)
		}
		d := or(e.OnBusy)
		if d.Kind == pbxapi.DestHangup {
			thisRef.cause = "busy"
		}
		return d
	}
	switch {
	case e.ForwardAlways != "":
		thisRef.step(o, o.Kind, "%s forwards every call to %s", o.Number, e.ForwardAlways)
		return forward(e.ForwardAlways), false
	case e.DND:
		thisRef.step(o, o.Kind, "%s is on do not disturb: as busy", o.Number)
		return busy(), false
	}
	answered, err := thisRef.e.Dialer.Ring(thisRef.ctx, thisRef.call, []Target{{Extension: &o}}, time.Duration(e.RingSeconds)*time.Second)
	switch {
	case err == nil:
		thisRef.step(o, o.Kind, "rings %s for %ds", o.Number, e.RingSeconds)
		thisRef.e.Observer.Answered(&o)
		thisRef.bridge(answered, "%s %q answers", o.Number, o.Name)
		return pbxapi.Destination{}, true
	case errors.Is(err, ErrUnavailable):
		thisRef.step(o, o.Kind, "%s has no device to ring: unavailable", o.Number)
		return or(e.OnUnavailable), false
	case errors.Is(err, ErrBusy):
		thisRef.step(o, o.Kind, "%s is busy", o.Number)
		return busy(), false
	}
	thisRef.step(o, o.Kind, "rings %s for %ds", o.Number, e.RingSeconds)
	if e.ForwardNoAnswer != "" {
		thisRef.step(o, o.Kind, "no answer: forwarded to %s", e.ForwardNoAnswer)
		return forward(e.ForwardNoAnswer), false
	}
	thisRef.step(o, o.Kind, "no answer")
	return or(e.OnNoAnswer), false
}

func (thisRef *run) ringGroup(o pbxapi.Object) (pbxapi.Destination, bool) {
	g := o.RingGroup
	var targets []Target
	for _, member := range g.Members {
		if member.ExtensionID != "" {
			if extension, ok := thisRef.e.Graph.ByID[member.ExtensionID]; ok && !extension.Disabled && !extension.Extension.DND {
				targets = append(targets, Target{Extension: &extension})
			}
			continue
		}
		if target, ok := thisRef.outside(member.Number); ok {
			targets = append(targets, target)
		}
	}
	thisRef.step(o, o.Kind, "rings %d member(s), %s, for %ds", len(targets), g.Strategy, g.RingSeconds)
	ring := time.Duration(g.RingSeconds) * time.Second
	var rounds [][]Target
	switch g.Strategy {
	case pbxapi.RingHunt:
		for _, t := range targets {
			rounds = append(rounds, []Target{t})
		}
	case pbxapi.RingMemoryHunt:
		for i := range targets {
			rounds = append(rounds, targets[:i+1])
		}
	case pbxapi.RingRandom:
		shuffled := slices.Clone(targets)
		shuffle := thisRef.e.Shuffle
		if shuffle == nil {
			shuffle = rand.Shuffle
		}
		shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		for _, t := range shuffled {
			rounds = append(rounds, []Target{t})
		}
	default:
		rounds = [][]Target{targets}
	}
	for _, round := range rounds {
		if len(round) == 0 {
			continue
		}
		answered, err := thisRef.e.Dialer.Ring(thisRef.ctx, thisRef.call, round, ring)
		if err == nil {
			if len(round) == 1 && round[0].Extension != nil {
				thisRef.e.Observer.Answered(round[0].Extension)
			} else {
				thisRef.e.Observer.Answered(nil)
			}
			thisRef.bridge(answered, "a member of %q answers", o.Name)
			return pbxapi.Destination{}, true
		}
		if thisRef.ctx.Err() != nil {
			thisRef.end("hangup", "the caller hung up")
			return pbxapi.Destination{}, true
		}
	}
	thisRef.step(o, o.Kind, "no answer")
	return g.OnNoAnswer, false
}

func (thisRef *run) ivr(o pbxapi.Object) (pbxapi.Destination, bool) {
	v := o.IVR
	greeting, hasGreeting := thisRef.e.Graph.ByID[v.GreetingID]
	name := "no greeting"
	if hasGreeting {
		name = fmt.Sprintf("%q", greeting.Name)
	}
	longest := 1
	for _, option := range v.Options {
		longest = max(longest, len(option.Digits))
	}
	if v.DirectDial {
		for number := range thisRef.e.Graph.Dial {
			longest = max(longest, len(number))
		}
	}
	thisRef.leg.Answer(thisRef.ctx)
	for try := 0; try <= v.Retries; try++ {
		pressed := ""
		if hasGreeting {
			digit, err := thisRef.leg.Play(thisRef.ctx, greeting, true)
			if err != nil {
				thisRef.end("hangup", "the caller hung up")
				return pbxapi.Destination{}, true
			}
			pressed = digit
		}
		more, err := thisRef.leg.Collect(thisRef.ctx, longest-len(pressed), time.Duration(v.TimeoutSeconds)*time.Second)
		if err != nil {
			thisRef.end("hangup", "the caller hung up")
			return pbxapi.Destination{}, true
		}
		pressed += more
		if pressed == "" {
			continue // the greeting again
		}
		for _, option := range v.Options {
			if option.Digits == pressed {
				thisRef.step(o, o.Kind, "plays %s; the caller presses %s", name, pressed)
				return option.Destination, false
			}
		}
		if target, ok := thisRef.e.Graph.Dial[pressed]; ok && v.DirectDial {
			thisRef.step(o, o.Kind, "plays %s; the caller dials %s directly", name, pressed)
			return pbxapi.Destination{Kind: target.Kind, ID: target.ID}, false
		}
		thisRef.step(o, o.Kind, "plays %s; the caller presses %s, which is no option", name, pressed)
		return v.OnInvalid, false
	}
	thisRef.step(o, o.Kind, "plays %s, waits %ds for digits %d time(s): none", name, v.TimeoutSeconds, v.Retries+1)
	return v.OnTimeout, false
}

func (thisRef *run) timeCondition(o pbxapi.Object) (pbxapi.Destination, bool) {
	c := o.TimeCondition
	switch c.Override {
	case pbxapi.OverrideOpen:
		thisRef.step(o, o.Kind, "forced open")
		return c.Open, false
	case pbxapi.OverrideClosed:
		thisRef.step(o, o.Kind, "forced closed")
		return c.Closed, false
	}
	schedule, ok := thisRef.e.Graph.ByID[c.ScheduleID]
	if !ok {
		thisRef.end("error", "its schedule is not there")
		thisRef.leg.Hangup("failure")
		return pbxapi.Destination{}, true
	}
	now := thisRef.e.Clock.Now()
	open, why := model.Open(*schedule.Schedule, now)
	if location, err := time.LoadLocation(schedule.Schedule.TimeZone); err == nil {
		now = now.In(location) // as the schedule reads it
	}
	thisRef.step(o, o.Kind, "%s at %s: %s", schedule.Name, now.Format("Mon 2006-01-02 15:04 MST"), why)
	if open {
		return c.Open, false
	}
	return c.Closed, false
}

// outside is number as a target through the outbound routes, without a
// class of service: where the PBX itself sends a call (a forward, a ring
// group's outside member).
func (thisRef *run) outside(number string) (Target, bool) {
	route, sent, ok := thisRef.e.Graph.Route(number)
	if !ok {
		return Target{}, false
	}
	for _, id := range route.Outbound.TrunkIDs {
		if trunk, ok := thisRef.e.Graph.ByID[id]; ok && !trunk.Disabled {
			return Target{Trunk: &trunk, Number: model.FormatFor(*trunk.Trunk, sent)}, true
		}
	}
	return Target{}, false
}

// dialOut sends number out through the outbound routes; from limits it by
// its class of service when an extension dials. Emergency numbers always
// go.
func (thisRef *run) dialOut(number string, from *pbxapi.Object) {
	emergency := slices.Contains(model.EmergencyNumbers, number)
	route, sent, ok := thisRef.e.Graph.Route(number)
	if !ok {
		thisRef.end("error", "no outbound route takes %s", number)
		thisRef.leg.Hangup("not found")
		return
	}
	category := route.Outbound.Category
	if from != nil && !emergency && category != pbxapi.CategoryEmergency {
		allowed := []string{pbxapi.CategoryLocal, pbxapi.CategoryNational, pbxapi.CategoryMobile, pbxapi.CategoryInternational}
		if cos, ok := thisRef.e.Graph.ByID[from.Extension.ClassOfServID]; ok {
			allowed = cos.ClassOfServ.Allowed
		}
		if !slices.Contains(allowed, category) {
			thisRef.step(route, pbxapi.KindOutbound, "takes %s as %s call", number, model.A(category))
			thisRef.end("error", "the extension's class of service does not allow %s calls", category)
			thisRef.leg.Hangup("forbidden")
			return
		}
	}
	for _, id := range route.Outbound.TrunkIDs {
		trunk, ok := thisRef.e.Graph.ByID[id]
		if !ok || trunk.Disabled {
			continue
		}
		thisRef.step(route, pbxapi.KindOutbound, "takes %s as %s call", number, model.A(category))
		out := model.FormatFor(*trunk.Trunk, sent)
		answered, err := thisRef.e.Dialer.Ring(thisRef.ctx, thisRef.call, []Target{{Trunk: &trunk, Number: out}}, 0)
		if err != nil {
			thisRef.end("external", "out through trunk %q as %s: %v", trunk.Name, out, err)
			thisRef.leg.Hangup("normal")
			return
		}
		thisRef.e.Observer.Answered(nil)
		thisRef.leg.Answer(thisRef.ctx)
		thisRef.end("external", "out through trunk %q as %s", trunk.Name, out)
		thisRef.e.Bridger.Bridge(thisRef.ctx, thisRef.leg, answered)
		return
	}
	thisRef.step(route, pbxapi.KindOutbound, "takes %s", number)
	thisRef.end("error", "none of its trunks is enabled")
	thisRef.leg.Hangup("failure")
}

// bridge joins the caller to the leg that answered, until either hangs up.
func (thisRef *run) bridge(answered Channel, detail string, args ...any) {
	thisRef.leg.Answer(thisRef.ctx)
	thisRef.end("answered", detail, args...)
	thisRef.e.Bridger.Bridge(thisRef.ctx, thisRef.leg, answered)
}
