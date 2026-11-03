package model

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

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

// Waits says whether kind holds a caller for something (ringing, digits, a program):
// a loop through them is a menu or a retry, not a fault.
func Waits(kind string) bool {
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
	for _, cycle := range thisRef.cycles(func(kind string) bool { return !Waits(kind) }) {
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
		if route, _, ok := thisRef.Route(number); ok {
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

// Route is the first outbound route taking dialled, what it sends, and whether
// one does.
func (thisRef *Graph) Route(dialled string) (pbxapi.Object, string, bool) {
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
