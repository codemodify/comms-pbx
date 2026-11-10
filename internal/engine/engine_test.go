package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/internal/model/modeltest"
	"github.com/codemodify/comms-pbx/pbxapi"
)

// script is a call's world in a test: what each leg and service does,
// and what the engine asked of them.
type script struct {
	// ring answers a round of targets: the first answering's name, or an
	// error.
	ring    func(round []string) (string, error)
	digits  []string // pressed at menus, in order
	lookup  func(pbxapi.Object) (string, error)
	program func(pbxapi.Object) (string, error)

	rounds     [][]string // the targets of each Ring, by extension number or outside number
	played     []string   // the prompts played
	bridged    []string   // who the caller was bridged to
	boxes      []string   // the voicemail boxes messages were left in
	hungUp     string
	steps      []string
	end        string
	answeredBy string
	hangups    int
	answered   bool // the caller's leg answered
}

type leg struct {
	s    *script
	name string
	next int
}

func (thisRef *leg) Answer(context.Context) error {
	if thisRef.name == "caller" {
		thisRef.s.answered = true
	}
	return nil
}
func (thisRef *leg) Play(ctx context.Context, prompt pbxapi.Object, _ bool) (string, error) {
	thisRef.s.played = append(thisRef.s.played, prompt.Name)
	return "", ctx.Err()
}
func (thisRef *leg) Collect(ctx context.Context, _ int, _ time.Duration) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if thisRef.next >= len(thisRef.s.digits) {
		return "", nil
	}
	thisRef.next++
	return thisRef.s.digits[thisRef.next-1], nil
}
func (thisRef *leg) Hangup(cause string) { thisRef.s.hungUp = cause }

func (thisRef *script) Ring(_ context.Context, _ Call, targets []Target, _ time.Duration) (Channel, error) {
	var round []string
	for _, target := range targets {
		if target.Extension != nil {
			round = append(round, target.Extension.Number)
		} else {
			round = append(round, target.Number)
		}
	}
	thisRef.rounds = append(thisRef.rounds, round)
	name, err := thisRef.ring(round)
	if err != nil {
		return nil, err
	}
	return &leg{s: thisRef, name: name}, nil
}

func (thisRef *script) Bridge(_ context.Context, _, b Channel) error {
	thisRef.bridged = append(thisRef.bridged, b.(*leg).name)
	return nil
}

func (thisRef *script) Lookup(_ context.Context, node pbxapi.Object, _ Call) (string, error) {
	return thisRef.lookup(node)
}

func (thisRef *script) Run(_ context.Context, node pbxapi.Object, _ Channel, _ Call) (string, error) {
	return thisRef.program(node)
}

func (thisRef *script) Leave(_ context.Context, box pbxapi.Object, _ Channel, _ Call) error {
	thisRef.boxes = append(thisRef.boxes, box.ID)
	return nil
}

func (thisRef *script) Step(o pbxapi.Object, kind, detail string) {
	thisRef.steps = append(thisRef.steps, kind+" "+o.ID+": "+detail)
}
func (thisRef *script) End(how, detail string) { thisRef.end = how + ": " + detail }
func (thisRef *script) Answered(by *pbxapi.Object) {
	if by != nil {
		thisRef.answeredBy = by.ID
	}
}
func (thisRef *script) Hangup() { thisRef.hangups++ }

// open is the test office at 10:00 on a Tuesday in New York.
var open = time.Date(2026, 11, 3, 10, 0, 0, 0, mustZone("America/New_York"))

func mustZone(name string) *time.Location {
	location, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return location
}

// call runs an inbound call to the main number with s, the office changed
// by change first.
func call(t *testing.T, s *script, change func(map[string]pbxapi.Object)) {
	t.Helper()
	objects := modeltest.Office()
	byID := map[string]pbxapi.Object{}
	for _, o := range objects {
		byID[o.ID] = o
	}
	if change != nil {
		change(byID)
		objects = objects[:0]
		for _, o := range byID {
			objects = append(objects, o)
		}
	}
	if s.ring == nil {
		s.ring = func([]string) (string, error) { return "", ErrNoAnswer }
	}
	e := &Engine{Graph: model.NewGraph(objects), Dialer: s, Bridger: s, Lookup: s, Programs: s, Voicemail: s,
		Clock: fixedClock(open), Observer: s, Shuffle: func(n int, swap func(i, j int)) { swap(0, n-1) }}
	e.Inbound(context.Background(), &leg{s: s, name: "caller"}, Call{To: "+12125550100", From: "+13105550000"})
}

func TestIVRToSalesRingsEveryoneAndBridgesWhoAnswers(t *testing.T) {
	s := &script{digits: []string{"1"}, ring: func(round []string) (string, error) { return "bob's phone", nil }}
	call(t, s, nil)
	if len(s.rounds) != 1 || strings.Join(s.rounds[0], ",") != "201,202" {
		t.Fatalf("rounds %v, want 201 and 202 at once", s.rounds)
	}
	if s.hangups != 1 {
		t.Fatalf("hangups told %d times", s.hangups)
	}
	if len(s.bridged) != 1 || s.bridged[0] != "bob's phone" || !strings.HasPrefix(s.end, "answered") {
		t.Fatalf("bridged %v, end %q", s.bridged, s.end)
	}
	if len(s.played) != 1 || s.played[0] != "greeting" {
		t.Fatalf("played %v", s.played)
	}
}

func TestRingStrategies(t *testing.T) {
	members := []pbxapi.RingMember{{ExtensionID: "alice"}, {ExtensionID: "bob"}, {Number: "92125550142"}}
	cases := map[string]string{
		pbxapi.RingHunt:       "201 | 202 | 12125550142",
		pbxapi.RingMemoryHunt: "201 | 201,202 | 201,202,12125550142",
		pbxapi.RingRandom:     "12125550142 | 202 | 201", // the test's shuffle swaps the first and the last
		pbxapi.RingAll:        "201,202,12125550142",
	}
	for strategy, want := range cases {
		s := &script{digits: []string{"1"}}
		call(t, s, func(o map[string]pbxapi.Object) {
			sales := o["sales"]
			group := *sales.RingGroup
			group.Strategy, group.Members = strategy, members
			sales.RingGroup = &group
			o["sales"] = sales
		})
		rounds := []string{}
		for _, round := range s.rounds {
			rounds = append(rounds, strings.Join(round, ","))
		}
		if got := strings.Join(rounds, " | "); got != want {
			t.Errorf("%s rang %q, want %q", strategy, got, want)
		}
		if len(s.boxes) != 1 || s.boxes[0] != "general" {
			t.Errorf("%s: no answer should leave a message in general, got %v (%s)", strategy, s.boxes, s.end)
		}
	}
}

func TestBusyAndDND(t *testing.T) {
	// support (2) is bob, whose busy calls hang up; alice's go to her box
	s := &script{digits: []string{"2"}, ring: func([]string) (string, error) { return "", ErrBusy }}
	call(t, s, nil)
	if !strings.HasPrefix(s.end, "hangup") || s.hungUp != "busy" {
		t.Fatalf("bob busy: %s, the caller told %q", s.end, s.hungUp)
	}
	s = &script{digits: []string{"201"}}
	call(t, s, func(o map[string]pbxapi.Object) {
		alice := o["alice"]
		e := *alice.Extension
		e.DND = true
		alice.Extension = &e
		o["alice"] = alice
	})
	if len(s.rounds) != 0 || len(s.boxes) != 1 || s.boxes[0] != "alice-vm" {
		t.Fatalf("alice on DND rang %v, boxes %v", s.rounds, s.boxes)
	}
}

func TestIVRRetriesThenTimesOut(t *testing.T) {
	s := &script{}
	call(t, s, nil)
	// the menu's two retries: the greeting three times, then on timeout to sales
	if len(s.played) != 3 {
		t.Fatalf("played %v, want the greeting three times", s.played)
	}
	if len(s.rounds) != 1 || len(s.boxes) != 1 {
		t.Fatalf("after the timeout: rounds %v, boxes %v", s.rounds, s.boxes)
	}
}

func TestLookupAndProgramChoose(t *testing.T) {
	hang := pbxapi.Destination{Kind: pbxapi.DestHangup}
	withNodes := func(o map[string]pbxapi.Object) {
		o["vip"] = pbxapi.Object{ID: "vip", Name: "vip", Kind: pbxapi.KindHTTPLookup, HTTPLookup: &pbxapi.HTTPLookup{URL: "https://crm.example/vip", TimeoutSeconds: 3,
			Results: []pbxapi.LookupResult{{Value: "vip", Destination: pbxapi.Destination{Kind: pbxapi.KindExtension, ID: "alice"}}},
			Default: pbxapi.Destination{Kind: pbxapi.KindProgram, ID: "bot"}, OnError: hang}}
		o["bot"] = pbxapi.Object{ID: "bot", Name: "bot", Kind: pbxapi.KindProgram, Program: &pbxapi.Program{Program: "agent", TimeoutSeconds: 60,
			Results:  []pbxapi.LookupResult{{Value: "human", Destination: pbxapi.Destination{Kind: pbxapi.KindRingGroup, ID: "sales"}}},
			OnReturn: hang, OnError: pbxapi.Destination{Kind: pbxapi.KindVoicemail, ID: "general"}}}
		route := o["in-main"]
		r := *route.Inbound
		r.Destination = pbxapi.Destination{Kind: pbxapi.KindHTTPLookup, ID: "vip"}
		route.Inbound = &r
		o["in-main"] = route
	}
	// a VIP goes to alice
	s := &script{lookup: func(pbxapi.Object) (string, error) { return "vip", nil }, ring: func([]string) (string, error) { return "alice's phone", nil }}
	call(t, s, withNodes)
	if len(s.rounds) != 1 || s.rounds[0][0] != "201" || len(s.bridged) != 1 || s.answeredBy != "alice" {
		t.Fatalf("vip: rounds %v, bridged %v, answered by %q, %s", s.rounds, s.bridged, s.answeredBy, s.end)
	}
	// anyone else meets the bot, which asks for a human: sales
	s = &script{lookup: func(pbxapi.Object) (string, error) { return "regular", nil },
		program: func(pbxapi.Object) (string, error) { return "human", nil }, ring: func([]string) (string, error) { return "bob's phone", nil }}
	call(t, s, withNodes)
	if len(s.rounds) != 1 || strings.Join(s.rounds[0], ",") != "201,202" {
		t.Fatalf("bot to human: rounds %v, %s", s.rounds, s.end)
	}
	// the CRM down: hang up; the bot failing: voicemail
	s = &script{lookup: func(pbxapi.Object) (string, error) { return "", errors.New("connection refused") }}
	call(t, s, withNodes)
	if !strings.HasPrefix(s.end, "hangup") {
		t.Fatalf("CRM down: %s", s.end)
	}
	s = &script{lookup: func(pbxapi.Object) (string, error) { return "", nil }, program: func(pbxapi.Object) (string, error) { return "", errors.New("crashed") }}
	call(t, s, withNodes)
	if len(s.boxes) != 1 || s.boxes[0] != "general" {
		t.Fatalf("bot failed: boxes %v, %s", s.boxes, s.end)
	}
	// the bot sends the caller to 202 itself
	s = &script{lookup: func(pbxapi.Object) (string, error) { return "", nil },
		program: func(pbxapi.Object) (string, error) { return "", Transfer{Number: "202"} }, ring: func([]string) (string, error) { return "bob's phone", nil }}
	call(t, s, withNodes)
	if len(s.rounds) != 1 || s.rounds[0][0] != "202" || !strings.Contains(strings.Join(s.steps, ";"), "sends the call to 202") {
		t.Fatalf("bot transferred: rounds %v, steps %v, %s", s.rounds, s.steps, s.end)
	}
}

func TestCallerHangsUpMidFlow(t *testing.T) {
	s := &script{}
	objects := modeltest.Office()
	ctx, cancel := context.WithCancel(context.Background())
	s.ring = func([]string) (string, error) { cancel(); return "", ErrNoAnswer } // the caller gives up while sales rings
	e := &Engine{Graph: model.NewGraph(objects), Dialer: s, Bridger: s, Lookup: s, Programs: s, Voicemail: s, Clock: fixedClock(open), Observer: s}
	s.digits = []string{"1"}
	e.Inbound(ctx, &leg{s: s, name: "caller"}, Call{To: "+12125550100"})
	if !strings.HasPrefix(s.end, "hangup") || len(s.boxes) != 0 {
		t.Fatalf("after the caller left: %s, boxes %v", s.end, s.boxes)
	}
}

func TestDialOutAnswersTheCaller(t *testing.T) {
	s := &script{ring: func([]string) (string, error) { return "the far end", nil }}
	objects := modeltest.Office()
	g := model.NewGraph(objects)
	alice := g.ByID["alice"]
	e := &Engine{Graph: g, Dialer: s, Bridger: s, Lookup: s, Programs: s, Voicemail: s, Clock: fixedClock(open), Observer: s}
	e.Internal(context.Background(), &leg{s: s, name: "caller"}, Call{From: alice.Number, To: "911", Extension: &alice})
	if !strings.HasPrefix(s.end, "external") || !s.answered || len(s.bridged) != 1 {
		t.Fatalf("911 out: %s, the caller answered %v, bridged %v", s.end, s.answered, s.bridged)
	}
}
