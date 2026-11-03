package model

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
)

// Graph is a tenant's objects, indexed for following calls.
type Graph struct {
	ByID     map[string]pbxapi.Object
	Dial     map[string]pbxapi.Object   // internal number → extension, ring group, IVR
	DIDs     map[string]pbxapi.Object   // E.164 → DID
	Devices  map[string][]pbxapi.Object // extension ID → its devices
	Inbound  []pbxapi.Object
	Outbound []pbxapi.Object // by Order, then name
}

// NewGraph indexes objects.
func NewGraph(objects []pbxapi.Object) *Graph {
	g := &Graph{ByID: map[string]pbxapi.Object{}, Dial: map[string]pbxapi.Object{}, DIDs: map[string]pbxapi.Object{}, Devices: map[string][]pbxapi.Object{}}
	for _, o := range objects {
		g.ByID[o.ID] = o
		switch o.Kind {
		case pbxapi.KindExtension, pbxapi.KindRingGroup, pbxapi.KindIVR:
			if o.Number != "" {
				g.Dial[o.Number] = o
			}
		case pbxapi.KindDID:
			g.DIDs[o.Number] = o
		case pbxapi.KindDevice:
			g.Devices[o.Device.ExtensionID] = append(g.Devices[o.Device.ExtensionID], o)
		case pbxapi.KindInbound:
			g.Inbound = append(g.Inbound, o)
		case pbxapi.KindOutbound:
			g.Outbound = append(g.Outbound, o)
		}
	}
	slices.SortFunc(g.Outbound, func(a, b pbxapi.Object) int {
		return cmp.Or(cmp.Compare(a.Outbound.Order, b.Outbound.Order), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return g
}

// passThrough kinds send a call on at once, with nothing heard: a loop
// of them only spins.
func passThrough(kind string) bool {
	return kind == pbxapi.KindTimeCondition || kind == pbxapi.KindHTTPLookup
}

// waits kinds hold a caller for something (ringing, digits, a program):
// a loop through them is a menu or a retry, not a fault.
func waits(kind string) bool {
	return kind == pbxapi.KindExtension || kind == pbxapi.KindRingGroup || kind == pbxapi.KindIVR || kind == pbxapi.KindProgram || kind == pbxapi.KindVoicemail
}

// Check finds what is wrong or odd in the graph as a whole.
func (thisRef *Graph) Check() []pbxapi.Problem {
	var problems []pbxapi.Problem
	add := func(severity, message string, ids ...string) {
		problems = append(problems, pbxapi.Problem{Severity: severity, Objects: ids, Message: message})
	}
	ids := slices.Sorted(func(yield func(string) bool) {
		for id := range thisRef.ByID {
			if !yield(id) {
				return
			}
		}
	})

	// loops: through pass-through objects only, an error; through
	// announcements too (no one waits), a warning
	for _, cycle := range thisRef.cycles(func(kind string) bool { return !waits(kind) }) {
		severity, message := "error", "calls loop here forever, at once"
		for _, id := range cycle {
			if !passThrough(thisRef.ByID[id].Kind) {
				severity, message = "warning", "calls loop here forever, playing announcements"
				break
			}
		}
		add(severity, message+": "+thisRef.names(cycle), cycle...)
	}

	// destinations disabled
	for _, id := range ids {
		o := thisRef.ByID[id]
		for what, d := range Destinations(o) {
			if target, ok := thisRef.ByID[d.ID]; ok && target.Disabled && !o.Disabled {
				add("error", fmt.Sprintf("%s %q sends calls (%s) to %s %q, which is disabled", o.Kind, o.Name, what, target.Kind, target.Name), o.ID, target.ID)
			}
		}
	}

	// what no call reaches
	reached := thisRef.reachable()
	for _, id := range ids {
		o := thisRef.ByID[id]
		if TakesCalls(o.Kind) && !reached[id] && !o.Disabled {
			add("warning", fmt.Sprintf("no call reaches %s %q: no number, and no route or object sends calls to it", o.Kind, o.Name), id)
		}
	}

	// DIDs without a route
	catchAll := false
	for _, r := range thisRef.Inbound {
		if r.Inbound.DIDID == "" && !r.Disabled {
			catchAll = true
		}
	}
	routed := map[string]bool{}
	seen := map[string]string{}
	for _, r := range thisRef.Inbound {
		routed[r.Inbound.DIDID] = true
		key := r.Inbound.DIDID + "|" + r.Inbound.CallerPattern
		if other, ok := seen[key]; ok && !r.Disabled {
			add("error", fmt.Sprintf("inbound routes %q and %q match the same calls", thisRef.ByID[other].Name, r.Name), other, r.ID)
		}
		if !r.Disabled {
			seen[key] = r.ID
		}
	}
	for _, id := range ids {
		o := thisRef.ByID[id]
		if o.Kind == pbxapi.KindDID && !routed[id] && !catchAll {
			add("warning", fmt.Sprintf("DID %s has no inbound route: its calls are refused", o.Number), id)
		}
		if o.Kind == pbxapi.KindExtension && len(thisRef.Devices[id]) == 0 && !o.Disabled {
			add("warning", fmt.Sprintf("extension %s %q has no device: it never rings", o.Number, o.Name), id)
		}
	}

	// numbers an outbound route would take too: the internal one wins
	for _, number := range slices.Sorted(func(yield func(string) bool) {
		for number := range thisRef.Dial {
			if !yield(number) {
				return
			}
		}
	}) {
		if route, _, ok := thisRef.outbound(number); ok {
			o := thisRef.Dial[number]
			add("warning", fmt.Sprintf("%s %q's number %s also matches outbound route %q: dialled inside, it reaches %s", o.Kind, o.Name, number, route.Name, o.Name), o.ID, route.ID)
		}
	}

	// emergency calls
	if len(thisRef.Outbound) > 0 {
		emergency := false
		for _, r := range thisRef.Outbound {
			if r.Outbound.Category == pbxapi.CategoryEmergency && !r.Disabled {
				emergency = true
			}
		}
		if !emergency {
			add("warning", "no outbound route is for emergency calls: dialling an emergency number fails")
		}
	}
	return problems
}

func (thisRef *Graph) names(ids []string) string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = fmt.Sprintf("%s %q", thisRef.ByID[id].Kind, thisRef.ByID[id].Name)
	}
	return strings.Join(append(names, names[0]), " → ")
}

// cycles finds the loops of destinations among objects whose kind keep
// accepts, each once, from its smallest ID.
func (thisRef *Graph) cycles(keep func(kind string) bool) [][]string {
	var found [][]string
	seen := map[string]bool{}
	var walk func(start, id string, path []string, onPath map[string]bool)
	walk = func(start, id string, path []string, onPath map[string]bool) {
		o := thisRef.ByID[id]
		for _, d := range sortedDestinations(o) {
			next, ok := thisRef.ByID[d.ID]
			if !ok || !keep(next.Kind) || next.ID < start {
				continue
			}
			if next.ID == start {
				key := strings.Join(path, ",")
				if !seen[key] {
					seen[key] = true
					found = append(found, slices.Clone(path))
				}
				continue
			}
			if onPath[next.ID] || len(path) > 64 {
				continue
			}
			onPath[next.ID] = true
			walk(start, next.ID, append(path, next.ID), onPath)
			delete(onPath, next.ID)
		}
	}
	for _, id := range slices.Sorted(func(yield func(string) bool) {
		for id := range thisRef.ByID {
			if !yield(id) {
				return
			}
		}
	}) {
		if keep(thisRef.ByID[id].Kind) {
			walk(id, id, []string{id}, map[string]bool{id: true})
		}
	}
	return found
}

func sortedDestinations(o pbxapi.Object) []pbxapi.Destination {
	all := Destinations(o)
	keys := slices.Sorted(func(yield func(string) bool) {
		for key := range all {
			if !yield(key) {
				return
			}
		}
	})
	out := make([]pbxapi.Destination, len(keys))
	for i, key := range keys {
		out[i] = all[key]
	}
	return out
}

// reachable are the objects some call reaches: from inbound routes, from
// internal numbers, and on from there.
func (thisRef *Graph) reachable() map[string]bool {
	reached := map[string]bool{}
	var queue []string
	push := func(id string) {
		if _, ok := thisRef.ByID[id]; ok && !reached[id] {
			reached[id] = true
			queue = append(queue, id)
		}
	}
	for _, o := range thisRef.ByID {
		if o.Kind == pbxapi.KindInbound || o.Number != "" {
			push(o.ID)
		}
	}
	for len(queue) > 0 {
		o := thisRef.ByID[queue[0]]
		queue = queue[1:]
		for _, d := range Destinations(o) {
			push(d.ID)
		}
		if o.Kind == pbxapi.KindExtension {
			push(o.Extension.VoicemailID) // its unanswered calls go there
		}
	}
	return reached
}

// outbound is the first route taking dialled, what it sends, and whether
// one does.
func (thisRef *Graph) outbound(dialled string) (pbxapi.Object, string, bool) {
	for _, route := range thisRef.Outbound {
		if route.Disabled {
			continue
		}
		for _, p := range route.Outbound.Patterns {
			pattern, err := ParsePattern(p)
			if err != nil {
				continue
			}
			if sent, ok := pattern.Match(dialled); ok {
				return route, sent, true
			}
		}
	}
	return pbxapi.Object{}, "", false
}

// FormatFor writes number as trunk wants it.
func FormatFor(trunk pbxapi.Trunk, number string) string {
	switch trunk.NumberFormat {
	case pbxapi.NumberE164NoPlus:
		return strings.TrimPrefix(number, "+")
	case pbxapi.NumberNational:
		if rest, ok := strings.CutPrefix(number, "+"+trunk.CountryCode); ok {
			return rest
		}
	}
	return number
}

// Trace follows a call through the graph without placing it.
func (thisRef *Graph) Trace(in pbxapi.TraceInput) pbxapi.Trace {
	t := &tracer{g: thisRef, in: in, at: in.At}
	if t.at.IsZero() {
		t.at = time.Now()
	}
	t.run()
	return t.trace
}

type tracer struct {
	g      *Graph
	in     pbxapi.TraceInput
	at     time.Time
	digits int
	trace  pbxapi.Trace
}

func (thisRef *tracer) step(o pbxapi.Object, kind, detail string, args ...any) {
	thisRef.trace.Steps = append(thisRef.trace.Steps, pbxapi.TraceStep{ObjectID: o.ID, Kind: kind, Name: o.Name, Detail: fmt.Sprintf(detail, args...)})
}

func (thisRef *tracer) end(how, detail string, args ...any) {
	thisRef.step(pbxapi.Object{}, "end", detail, args...)
	thisRef.trace.End = how
}

func (thisRef *tracer) run() {
	if thisRef.in.ExtensionID != "" {
		from, ok := thisRef.g.ByID[thisRef.in.ExtensionID]
		if !ok || from.Kind != pbxapi.KindExtension {
			thisRef.end("error", "the calling extension is not there")
			return
		}
		thisRef.step(from, pbxapi.KindExtension, "%s dials %s", from.Number, thisRef.in.To)
		if target, ok := thisRef.g.Dial[thisRef.in.To]; ok {
			thisRef.follow(pbxapi.Destination{Kind: target.Kind, ID: target.ID})
			return
		}
		thisRef.dialOut(thisRef.in.To, &from)
		return
	}
	did, ok := thisRef.g.DIDs[thisRef.in.To]
	if !ok {
		thisRef.end("error", "%s is none of the tenant's DIDs", thisRef.in.To)
		return
	}
	if did.Disabled {
		thisRef.end("error", "DID %s is disabled", did.Number)
		return
	}
	thisRef.step(did, pbxapi.KindDID, "a call from %s to %s", cmp.Or(thisRef.in.From, "an unknown caller"), did.Number)
	var best *pbxapi.Object
	score := -1
	for i, r := range thisRef.g.Inbound {
		if r.Disabled || (r.Inbound.DIDID != "" && r.Inbound.DIDID != did.ID) {
			continue
		}
		if r.Inbound.CallerPattern != "" && !MatchCaller(r.Inbound.CallerPattern, thisRef.in.From) {
			continue
		}
		s := 0
		if r.Inbound.DIDID != "" {
			s += 2
		}
		if r.Inbound.CallerPattern != "" {
			s++
		}
		if s > score {
			best, score = &thisRef.g.Inbound[i], s
		}
	}
	if best == nil {
		thisRef.end("error", "no inbound route takes it: refused")
		return
	}
	detail := "matches"
	if best.Inbound.CallerPattern != "" {
		detail += " callers " + best.Inbound.CallerPattern
	}
	if best.Inbound.CallerIDPrefix != "" {
		detail += fmt.Sprintf(", caller ID prefixed %q", best.Inbound.CallerIDPrefix)
	}
	thisRef.step(*best, pbxapi.KindInbound, "%s", detail)
	thisRef.follow(best.Inbound.Destination)
}

// dialOut sends number out through the outbound routes; from limits it by
// its class of service when an extension dials.
func (thisRef *tracer) dialOut(number string, from *pbxapi.Object) {
	emergency := slices.Contains(EmergencyNumbers, number)
	route, sent, ok := thisRef.g.outbound(number)
	if !ok {
		thisRef.end("error", "no outbound route takes %s", number)
		return
	}
	category := route.Outbound.Category
	if from != nil && !emergency && category != pbxapi.CategoryEmergency {
		allowed := []string{pbxapi.CategoryLocal, pbxapi.CategoryNational, pbxapi.CategoryMobile, pbxapi.CategoryInternational}
		if cos, ok := thisRef.g.ByID[from.Extension.ClassOfServID]; ok {
			allowed = cos.ClassOfServ.Allowed
		}
		if !slices.Contains(allowed, category) {
			thisRef.step(route, pbxapi.KindOutbound, "takes %s as %s call", number, A(category))
			thisRef.end("error", "the extension's class of service does not allow %s calls", category)
			return
		}
	}
	for _, id := range route.Outbound.TrunkIDs {
		trunk, ok := thisRef.g.ByID[id]
		if !ok || trunk.Disabled {
			continue
		}
		thisRef.step(route, pbxapi.KindOutbound, "takes %s as %s call", number, A(category))
		thisRef.end("external", "out through trunk %q as %s", trunk.Name, FormatFor(*trunk.Trunk, sent))
		return
	}
	thisRef.step(route, pbxapi.KindOutbound, "takes %s", number)
	thisRef.end("error", "none of its trunks is enabled")
}

// follow goes from d until the call ends.
func (thisRef *tracer) follow(d pbxapi.Destination) {
	visits := map[string]int{}
	for steps := 0; steps < 100; steps++ {
		switch d.Kind {
		case pbxapi.DestHangup:
			thisRef.end("hangup", "hung up")
			return
		case pbxapi.DestExternal:
			if target, ok := thisRef.g.Dial[d.Number]; ok {
				d = pbxapi.Destination{Kind: target.Kind, ID: target.ID}
				continue
			}
			thisRef.dialOut(d.Number, nil)
			return
		}
		o, ok := thisRef.g.ByID[d.ID]
		if !ok {
			thisRef.end("error", "%s %s is not there", d.Kind, d.ID)
			return
		}
		visits[o.ID]++
		if visits[o.ID] > 5 && !waits(o.Kind) || visits[o.ID] > 20 {
			thisRef.end("loop", "the call goes round %s %q again and again", o.Kind, o.Name)
			return
		}
		if o.Disabled {
			thisRef.step(o, o.Kind, "is disabled")
			thisRef.end("error", "the call fails")
			return
		}
		next, done := thisRef.at1(o)
		if done {
			return
		}
		d = next
	}
	thisRef.end("loop", "the call takes more than 100 steps")
}

// at1 is what happens at o: where the call goes next, or that it ended.
func (thisRef *tracer) at1(o pbxapi.Object) (pbxapi.Destination, bool) {
	switch o.Kind {
	case pbxapi.KindExtension:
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
		switch {
		case e.ForwardAlways != "":
			thisRef.step(o, o.Kind, "%s forwards every call to %s", o.Number, e.ForwardAlways)
			return pbxapi.Destination{Kind: pbxapi.DestExternal, Number: e.ForwardAlways}, false
		case e.DND:
			thisRef.step(o, o.Kind, "%s is on do not disturb: as busy", o.Number)
			if e.ForwardBusy != "" {
				return pbxapi.Destination{Kind: pbxapi.DestExternal, Number: e.ForwardBusy}, false
			}
			return or(e.OnBusy), false
		case len(thisRef.g.Devices[o.ID]) == 0:
			thisRef.step(o, o.Kind, "%s has no device: unavailable", o.Number)
			return or(e.OnUnavailable), false
		}
		thisRef.step(o, o.Kind, "rings %s's %d device(s) for %ds", o.Number, len(thisRef.g.Devices[o.ID]), e.RingSeconds)
		if thisRef.in.Answer {
			thisRef.end("answered", "%s %q answers", o.Number, o.Name)
			return pbxapi.Destination{}, true
		}
		if e.ForwardNoAnswer != "" {
			thisRef.step(o, o.Kind, "no answer: forwarded to %s", e.ForwardNoAnswer)
			return pbxapi.Destination{Kind: pbxapi.DestExternal, Number: e.ForwardNoAnswer}, false
		}
		thisRef.step(o, o.Kind, "no answer")
		return or(e.OnNoAnswer), false
	case pbxapi.KindRingGroup:
		g := o.RingGroup
		thisRef.step(o, o.Kind, "rings %d member(s), %s, for %ds", len(g.Members), g.Strategy, g.RingSeconds)
		if thisRef.in.Answer {
			thisRef.end("answered", "a member of %q answers", o.Name)
			return pbxapi.Destination{}, true
		}
		thisRef.step(o, o.Kind, "no answer")
		return g.OnNoAnswer, false
	case pbxapi.KindIVR:
		v := o.IVR
		greeting := "no greeting"
		if prompt, ok := thisRef.g.ByID[v.GreetingID]; ok {
			greeting = fmt.Sprintf("%q", prompt.Name)
		}
		if thisRef.digits >= len(thisRef.in.Digits) {
			thisRef.step(o, o.Kind, "plays %s, waits %ds for digits %d time(s): none", greeting, v.TimeoutSeconds, v.Retries+1)
			return v.OnTimeout, false
		}
		pressed := thisRef.in.Digits[thisRef.digits]
		thisRef.digits++
		for _, option := range v.Options {
			if option.Digits == pressed {
				thisRef.step(o, o.Kind, "plays %s; the caller presses %s", greeting, pressed)
				return option.Destination, false
			}
		}
		if target, ok := thisRef.g.Dial[pressed]; ok && v.DirectDial {
			thisRef.step(o, o.Kind, "plays %s; the caller dials %s directly", greeting, pressed)
			return pbxapi.Destination{Kind: target.Kind, ID: target.ID}, false
		}
		thisRef.step(o, o.Kind, "plays %s; the caller presses %s, which is no option", greeting, pressed)
		return v.OnInvalid, false
	case pbxapi.KindTimeCondition:
		c := o.TimeCondition
		switch c.Override {
		case pbxapi.OverrideOpen:
			thisRef.step(o, o.Kind, "forced open")
			return c.Open, false
		case pbxapi.OverrideClosed:
			thisRef.step(o, o.Kind, "forced closed")
			return c.Closed, false
		}
		schedule, ok := thisRef.g.ByID[c.ScheduleID]
		if !ok {
			thisRef.end("error", "its schedule is not there")
			return pbxapi.Destination{}, true
		}
		open, why := Open(*schedule.Schedule, thisRef.at)
		at := thisRef.at
		if location, err := time.LoadLocation(schedule.Schedule.TimeZone); err == nil {
			at = at.In(location) // as the schedule reads it
		}
		thisRef.step(o, o.Kind, "%s at %s: %s", schedule.Name, at.Format("Mon 2006-01-02 15:04 MST"), why)
		if open {
			return c.Open, false
		}
		return c.Closed, false
	case pbxapi.KindAnnouncement:
		prompt := thisRef.g.ByID[o.Announcement.PromptID]
		thisRef.step(o, o.Kind, "plays %q", prompt.Name)
		return o.Announcement.Then, false
	case pbxapi.KindVoicemail:
		thisRef.step(o, o.Kind, "takes a message")
		thisRef.end("voicemail", "the caller leaves a message in %q", o.Name)
		return pbxapi.Destination{}, true
	case pbxapi.KindHTTPLookup:
		thisRef.step(o, o.Kind, "asks %s; a trace cannot know the answer, so it follows the default", o.HTTPLookup.URL)
		return o.HTTPLookup.Default, false
	case pbxapi.KindProgram:
		thisRef.step(o, o.Kind, "hands the call to program %q", o.Program.Program)
		thisRef.end("program", "the program drives the call from here")
		return pbxapi.Destination{}, true
	}
	thisRef.end("error", "%s %q takes no calls", o.Kind, o.Name)
	return pbxapi.Destination{}, true
}
