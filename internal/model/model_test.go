package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
)

func TestPatterns(t *testing.T) {
	cases := []struct {
		pattern pbxapi.DialPattern
		dialled string
		sent    string
		ok      bool
	}{
		{pbxapi.DialPattern{Prefix: "9", Match: "NXXNXXXXXX", Prepend: "+1"}, "92125550100", "+12125550100", true},
		{pbxapi.DialPattern{Prefix: "9", Match: "NXXNXXXXXX", Prepend: "+1"}, "91125550100", "", false}, // N is 2-9
		{pbxapi.DialPattern{Prefix: "9", Match: "NXXNXXXXXX"}, "2125550100", "", false},                 // no prefix
		{pbxapi.DialPattern{Prefix: "9", Match: "NXXNXXXXXX"}, "921255501001", "", false},               // too long
		{pbxapi.DialPattern{Prefix: "9011", Match: ".", Prepend: "+"}, "9011493012345", "+493012345", true},
		{pbxapi.DialPattern{Prefix: "9011", Match: "."}, "9011", "", false}, // "." is one or more
		{pbxapi.DialPattern{Match: "91!"}, "91", "91", true},                // "!" zero or more
		{pbxapi.DialPattern{Match: "911"}, "911", "911", true},
		{pbxapi.DialPattern{Match: "[2-46]XX"}, "345", "345", true},
		{pbxapi.DialPattern{Match: "[2-46]XX"}, "545", "", false},
		{pbxapi.DialPattern{Match: "+1NXXNXXXXXX"}, "+12125550100", "+12125550100", true},
		{pbxapi.DialPattern{Match: "*7Z"}, "*72", "*72", true},
	}
	for _, c := range cases {
		p, err := ParsePattern(c.pattern)
		if err != nil {
			t.Fatalf("%+v: %v", c.pattern, err)
		}
		sent, ok := p.Match(c.dialled)
		if ok != c.ok || sent != c.sent {
			t.Errorf("%+v on %q = %q, %v; want %q, %v", c.pattern, c.dialled, sent, ok, c.sent, c.ok)
		}
	}
	for _, bad := range []string{"", "X.X", "[", "[]", "[9-2]", "A", "1 2"} {
		if _, err := ParsePattern(pbxapi.DialPattern{Match: bad}); !errors.Is(err, pbxapi.ErrInvalid) {
			t.Errorf("pattern %q: %v, want invalid", bad, err)
		}
	}
}

func TestSchedule(t *testing.T) {
	s := pbxapi.Schedule{TimeZone: "America/New_York",
		Weekly: []pbxapi.WeeklyHours{{Days: []string{"mon", "tue", "wed", "thu", "fri"}, From: "09:00", To: "17:30"}},
		Closed: []pbxapi.DateRange{{From: "2026-12-24", To: "2026-12-26", Name: "Christmas"}}}
	if err := normalizeSchedule(&s); err != nil {
		t.Fatal(err)
	}
	ny, _ := time.LoadLocation("America/New_York")
	cases := []struct {
		at   time.Time
		open bool
	}{
		{time.Date(2026, 11, 3, 9, 0, 0, 0, ny), true},         // a Tuesday, opening
		{time.Date(2026, 11, 3, 17, 29, 0, 0, ny), true},       //
		{time.Date(2026, 11, 3, 17, 30, 0, 0, ny), false},      // closing: the end is not in
		{time.Date(2026, 11, 7, 12, 0, 0, 0, ny), false},       // Saturday
		{time.Date(2026, 12, 24, 12, 0, 0, 0, ny), false},      // Christmas Eve, a Thursday
		{time.Date(2026, 11, 3, 14, 30, 0, 0, time.UTC), true}, // 09:30 in New York
	}
	for _, c := range cases {
		if open, why := Open(s, c.at); open != c.open {
			t.Errorf("%v: open %v (%s), want %v", c.at, open, why, c.open)
		}
	}
	for _, bad := range []pbxapi.Schedule{
		{TimeZone: "Mars/Olympus", Weekly: s.Weekly},
		{TimeZone: "UTC"},
		{TimeZone: "UTC", Weekly: []pbxapi.WeeklyHours{{Days: []string{"mon"}, From: "18:00", To: "09:00"}}},
		{TimeZone: "UTC", Weekly: []pbxapi.WeeklyHours{{Days: []string{"monday"}, From: "09:00", To: "17:00"}}},
		{TimeZone: "UTC", Weekly: s.Weekly, Closed: []pbxapi.DateRange{{From: "2026-12-26", To: "2026-12-24"}}},
	} {
		if err := normalizeSchedule(&bad); !errors.Is(err, pbxapi.ErrInvalid) {
			t.Errorf("%+v: %v, want invalid", bad, err)
		}
	}
}

func TestNormalize(t *testing.T) {
	device := pbxapi.Object{TenantID: "t", Kind: pbxapi.KindDevice, Name: "Alice's desk", Device: &pbxapi.Device{ExtensionID: "e", MAC: "00:15:65:AB:CD:EF"}}
	if err := Normalize(&device); err != nil {
		t.Fatal(err)
	}
	d := device.Device
	if len(d.Username) != 12 || len(d.Secret) != 24 || d.MAC != "001565abcdef" || d.Type != pbxapi.DevicePhone ||
		strings.Join(d.Codecs, ",") != "pcmu,pcma,g722,opus" || d.MaxContacts != 1 {
		t.Fatalf("device %+v", d)
	}
	claims := Claims(device)
	if len(claims) != 2 || claims[0].Scope != "sip:t" || claims[1].Key != "001565abcdef" {
		t.Fatalf("claims %+v", claims)
	}
	if refs := Refs(device); len(refs) != 1 || refs[0].ID != "e" || refs[0].Kinds[0] != pbxapi.KindExtension {
		t.Fatalf("refs %+v", refs)
	}

	bad := []pbxapi.Object{
		{Kind: pbxapi.KindExtension, Name: "x", Number: "911", Extension: &pbxapi.Extension{}},
		{Kind: pbxapi.KindExtension, Name: "x", Number: "1", Extension: &pbxapi.Extension{}},
		{Kind: pbxapi.KindExtension, Name: "x", Extension: &pbxapi.Extension{}},
		{Kind: pbxapi.KindExtension, Name: "x", Number: "201", Extension: &pbxapi.Extension{}, Device: &pbxapi.Device{}},
		{Kind: pbxapi.KindExtension, Name: "x", Number: "201"},
		{Kind: "fax", Name: "x"},
		{Kind: pbxapi.KindDevice, Name: "x", Device: &pbxapi.Device{ExtensionID: "e", Secret: "short"}},
		{Kind: pbxapi.KindDID, Name: "x", Number: "5550100", DID: &pbxapi.DID{TrunkID: "t"}},
		{Kind: pbxapi.KindTrunk, Name: "x", Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkRegister, Host: "sip.example.com"}},
		{Kind: pbxapi.KindTrunk, Name: "x", Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkIP, Host: "sip.example.com", NumberFormat: pbxapi.NumberNational}},
		{Kind: pbxapi.KindIVR, Name: "x", IVR: &pbxapi.IVR{Options: []pbxapi.IVROption{{Digits: "1", Destination: pbxapi.Destination{Kind: pbxapi.DestHangup}}, {Digits: "1", Destination: pbxapi.Destination{Kind: pbxapi.DestHangup}}},
			OnTimeout: pbxapi.Destination{Kind: pbxapi.DestHangup}, OnInvalid: pbxapi.Destination{Kind: pbxapi.DestHangup}}},
		{Kind: pbxapi.KindIVR, Name: "x", IVR: &pbxapi.IVR{OnTimeout: pbxapi.Destination{Kind: pbxapi.KindDevice, ID: "d"}, OnInvalid: pbxapi.Destination{Kind: pbxapi.DestHangup}}},
		{Kind: pbxapi.KindHTTPLookup, Name: "x", HTTPLookup: &pbxapi.HTTPLookup{URL: "ftp://x", Default: pbxapi.Destination{Kind: pbxapi.DestHangup}, OnError: pbxapi.Destination{Kind: pbxapi.DestHangup}}},
	}
	for _, o := range bad {
		if err := Normalize(&o); !errors.Is(err, pbxapi.ErrInvalid) {
			t.Errorf("%+v: %v, want invalid", o, err)
		}
	}
}

// office is a small company's PBX, every object's ID its name.
func office() *Graph {
	hang := pbxapi.Destination{Kind: pbxapi.DestHangup}
	to := func(kind, id string) pbxapi.Destination { return pbxapi.Destination{Kind: kind, ID: id} }
	objects := []pbxapi.Object{
		{ID: "trunk", Kind: pbxapi.KindTrunk, Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkRegister, Host: "sip.example.com", Username: "u", Secret: "s", NumberFormat: pbxapi.NumberE164NoPlus}},
		{ID: "main", Kind: pbxapi.KindDID, Number: "+12125550100", DID: &pbxapi.DID{TrunkID: "trunk"}},
		{ID: "direct-alice", Kind: pbxapi.KindDID, Number: "+12125550101", DID: &pbxapi.DID{TrunkID: "trunk"}},
		{ID: "in-main", Kind: pbxapi.KindInbound, Inbound: &pbxapi.InboundRoute{DIDID: "main", Destination: to(pbxapi.KindTimeCondition, "hours")}},
		{ID: "in-vip", Kind: pbxapi.KindInbound, Inbound: &pbxapi.InboundRoute{DIDID: "main", CallerPattern: "+1917.", Destination: to(pbxapi.KindExtension, "alice")}},
		{ID: "in-alice", Kind: pbxapi.KindInbound, Inbound: &pbxapi.InboundRoute{DIDID: "direct-alice", Destination: to(pbxapi.KindExtension, "alice")}},
		{ID: "business", Kind: pbxapi.KindSchedule, Schedule: &pbxapi.Schedule{TimeZone: "America/New_York",
			Weekly: []pbxapi.WeeklyHours{{Days: []string{"mon", "tue", "wed", "thu", "fri"}, From: "09:00", To: "17:30"}},
			Closed: []pbxapi.DateRange{{From: "2026-12-25", To: "2026-12-25", Name: "Christmas"}}}},
		{ID: "hours", Kind: pbxapi.KindTimeCondition, TimeCondition: &pbxapi.TimeCondition{ScheduleID: "business", Open: to(pbxapi.KindIVR, "menu"), Closed: to(pbxapi.KindAnnouncement, "closed")}},
		{ID: "greeting", Kind: pbxapi.KindPrompt, Prompt: &pbxapi.Prompt{Text: "Press 1 for sales, 2 for support"}},
		{ID: "closed-prompt", Kind: pbxapi.KindPrompt, Prompt: &pbxapi.Prompt{Text: "We are closed"}},
		{ID: "menu", Kind: pbxapi.KindIVR, Number: "500", IVR: &pbxapi.IVR{GreetingID: "greeting", DirectDial: true, TimeoutSeconds: 5, Retries: 2,
			Options:   []pbxapi.IVROption{{Digits: "1", Destination: to(pbxapi.KindRingGroup, "sales")}, {Digits: "2", Destination: to(pbxapi.KindExtension, "bob")}},
			OnTimeout: to(pbxapi.KindRingGroup, "sales"), OnInvalid: to(pbxapi.KindIVR, "menu")}},
		{ID: "closed", Kind: pbxapi.KindAnnouncement, Announcement: &pbxapi.Announcement{PromptID: "closed-prompt", Then: to(pbxapi.KindVoicemail, "general")}},
		{ID: "sales", Kind: pbxapi.KindRingGroup, Number: "600", RingGroup: &pbxapi.RingGroup{Strategy: pbxapi.RingAll, RingSeconds: 20,
			Members: []pbxapi.RingMember{{ExtensionID: "alice"}, {ExtensionID: "bob"}}, OnNoAnswer: to(pbxapi.KindVoicemail, "general")}},
		{ID: "general", Kind: pbxapi.KindVoicemail, Voicemail: &pbxapi.Voicemail{}},
		{ID: "alice-vm", Kind: pbxapi.KindVoicemail, Voicemail: &pbxapi.Voicemail{}},
		{ID: "alice", Kind: pbxapi.KindExtension, Number: "201", Extension: &pbxapi.Extension{VoicemailID: "alice-vm", RingSeconds: 25}},
		{ID: "bob", Kind: pbxapi.KindExtension, Number: "202", Extension: &pbxapi.Extension{RingSeconds: 25, ClassOfServID: "local-only", OnNoAnswer: &hang}},
		{ID: "alice-phone", Kind: pbxapi.KindDevice, Device: &pbxapi.Device{ExtensionID: "alice"}},
		{ID: "bob-phone", Kind: pbxapi.KindDevice, Device: &pbxapi.Device{ExtensionID: "bob"}},
		{ID: "local-only", Kind: pbxapi.KindClassOfServ, ClassOfServ: &pbxapi.ClassOfServ{Allowed: []string{pbxapi.CategoryLocal, pbxapi.CategoryNational}}},
		{ID: "out-us", Kind: pbxapi.KindOutbound, Outbound: &pbxapi.OutboundRoute{Order: 1, Category: pbxapi.CategoryNational, TrunkIDs: []string{"trunk"},
			Patterns: []pbxapi.DialPattern{{Prefix: "9", Match: "NXXNXXXXXX", Prepend: "+1"}, {Match: "+1NXXNXXXXXX"}}}},
		{ID: "out-intl", Kind: pbxapi.KindOutbound, Outbound: &pbxapi.OutboundRoute{Order: 2, Category: pbxapi.CategoryInternational, TrunkIDs: []string{"trunk"},
			Patterns: []pbxapi.DialPattern{{Prefix: "9011", Match: ".", Prepend: "+"}}}},
		{ID: "out-911", Kind: pbxapi.KindOutbound, Outbound: &pbxapi.OutboundRoute{Order: 0, Category: pbxapi.CategoryEmergency, TrunkIDs: []string{"trunk"},
			Patterns: []pbxapi.DialPattern{{Match: "911"}, {Prefix: "9", Match: "911"}}}},
	}
	for i := range objects {
		objects[i].Name = objects[i].ID
	}
	return NewGraph(objects)
}

func TestTrace(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	tuesday := time.Date(2026, 11, 3, 10, 0, 0, 0, ny)
	night := time.Date(2026, 11, 3, 22, 0, 0, 0, ny)
	christmas := time.Date(2026, 12, 25, 10, 0, 0, 0, ny)
	cases := []struct {
		name string
		in   pbxapi.TraceInput
		end  string
		last string // in the last step's detail
		via  []string
	}{
		{"open, press 2, bob answers", pbxapi.TraceInput{To: "+12125550100", From: "+12125559999", At: tuesday, Digits: []string{"2"}, Answer: true},
			"answered", "202", []string{"main", "in-main", "hours", "menu", "bob"}},
		{"open, nothing pressed, sales, nobody answers", pbxapi.TraceInput{To: "+12125550100", At: tuesday},
			"voicemail", "general", []string{"hours", "menu", "sales", "general"}},
		{"open, wrong digit, then 1", pbxapi.TraceInput{To: "+12125550100", At: tuesday, Digits: []string{"7", "1"}, Answer: true},
			"answered", "sales", []string{"menu", "sales"}}, // menu twice: 7 is no option
		{"open, dials 201 directly", pbxapi.TraceInput{To: "+12125550100", At: tuesday, Digits: []string{"201"}},
			"voicemail", "alice-vm", []string{"menu", "alice", "alice-vm"}},
		{"at night", pbxapi.TraceInput{To: "+12125550100", At: night},
			"voicemail", "general", []string{"hours", "closed", "general"}},
		{"Christmas", pbxapi.TraceInput{To: "+12125550100", At: christmas},
			"voicemail", "general", []string{"hours", "closed"}},
		{"a VIP's mobile goes to alice", pbxapi.TraceInput{To: "+12125550100", From: "+19175550123", At: night, Answer: true},
			"answered", "201", []string{"in-vip", "alice"}},
		{"alice's direct number", pbxapi.TraceInput{To: "+12125550101", At: night, Answer: true},
			"answered", "201", []string{"in-alice", "alice"}},
		{"a number not ours", pbxapi.TraceInput{To: "+12125550199"}, "error", "none of the tenant's DIDs", nil},
		{"alice dials bob", pbxapi.TraceInput{ExtensionID: "alice", To: "202", Answer: true}, "answered", "202", []string{"alice", "bob"}},
		{"bob dials the sales group", pbxapi.TraceInput{ExtensionID: "bob", To: "600", Answer: true}, "answered", "sales", []string{"bob", "sales"}},
		{"bob dials a US number", pbxapi.TraceInput{ExtensionID: "bob", To: "92125550142"}, "external", "as 12125550142", []string{"bob", "out-us"}},
		{"bob may not dial abroad", pbxapi.TraceInput{ExtensionID: "bob", To: "9011493012345"}, "error", "does not allow international", []string{"out-intl"}},
		{"alice may", pbxapi.TraceInput{ExtensionID: "alice", To: "9011493012345"}, "external", "as 493012345", []string{"out-intl"}},
		{"bob dials 911", pbxapi.TraceInput{ExtensionID: "bob", To: "911"}, "external", "as 911", []string{"out-911"}},
		{"bob dials 9911", pbxapi.TraceInput{ExtensionID: "bob", To: "9911"}, "external", "as 911", []string{"out-911"}},
		{"a number nobody routes", pbxapi.TraceInput{ExtensionID: "bob", To: "12345"}, "error", "no outbound route", nil},
	}
	g := office()
	for _, c := range cases {
		trace := g.Trace(c.in)
		var visited []string
		for _, step := range trace.Steps {
			if step.ObjectID != "" && (len(visited) == 0 || visited[len(visited)-1] != step.ObjectID) {
				visited = append(visited, step.ObjectID)
			}
		}
		last := trace.Steps[len(trace.Steps)-1].Detail
		if trace.End != c.end || !strings.Contains(last, c.last) || !inOrder(visited, c.via) {
			t.Errorf("%s: ended %s (%q) through %v; want %s (%q) through %v", c.name, trace.End, last, visited, c.end, c.last, c.via)
			for _, step := range trace.Steps {
				t.Logf("  %s %s: %s", step.Kind, step.Name, step.Detail)
			}
		}
	}
}

// inOrder says whether want appear in got in their order.
func inOrder(got, want []string) bool {
	i := 0
	for _, id := range got {
		if i < len(want) && id == want[i] {
			i++
		}
	}
	return i == len(want)
}

func TestTraceForwardAndDND(t *testing.T) {
	g := office()
	alice := g.ByID["alice"]
	alice.Extension.ForwardAlways = "92125550142"
	trace := g.Trace(pbxapi.TraceInput{To: "+12125550101"})
	if trace.End != "external" {
		t.Fatalf("forwarded: %+v", trace)
	}
	alice.Extension.ForwardAlways, alice.Extension.DND = "", true
	trace = g.Trace(pbxapi.TraceInput{To: "+12125550101", Answer: true})
	if trace.End != "voicemail" {
		t.Fatalf("DND: %+v", trace)
	}
	alice.Extension.DND, alice.Extension.ForwardAlways = false, "202" // an internal number
	trace = g.Trace(pbxapi.TraceInput{To: "+12125550101", Answer: true})
	if trace.End != "answered" || !strings.Contains(trace.Steps[len(trace.Steps)-1].Detail, "202") {
		t.Fatalf("forwarded inside: %+v", trace)
	}
}

func TestCheck(t *testing.T) {
	g := office()
	if problems := g.Check(); len(problems) != 0 {
		t.Fatalf("a sound office has problems: %+v", problems)
	}

	// a loop of time conditions; an orphan IVR; a DID without a route; a
	// disabled destination; an extension without devices; no emergency route
	hang := pbxapi.Destination{Kind: pbxapi.DestHangup}
	objects := []pbxapi.Object{}
	for _, o := range g.ByID {
		if o.ID != "out-911" && o.ID != "bob-phone" {
			objects = append(objects, o)
		}
	}
	objects = append(objects,
		pbxapi.Object{ID: "a", Name: "a", Kind: pbxapi.KindTimeCondition, TimeCondition: &pbxapi.TimeCondition{ScheduleID: "business", Open: pbxapi.Destination{Kind: pbxapi.KindTimeCondition, ID: "b"}, Closed: hang}},
		pbxapi.Object{ID: "b", Name: "b", Kind: pbxapi.KindTimeCondition, TimeCondition: &pbxapi.TimeCondition{ScheduleID: "business", Open: pbxapi.Destination{Kind: pbxapi.KindTimeCondition, ID: "a"}, Closed: hang}},
		pbxapi.Object{ID: "orphan", Name: "orphan", Kind: pbxapi.KindIVR, IVR: &pbxapi.IVR{OnTimeout: hang, OnInvalid: hang}},
		pbxapi.Object{ID: "spare", Name: "spare", Kind: pbxapi.KindDID, Number: "+12125550102", DID: &pbxapi.DID{TrunkID: "trunk"}},
		pbxapi.Object{ID: "off", Name: "off", Kind: pbxapi.KindVoicemail, Disabled: true, Voicemail: &pbxapi.Voicemail{}},
		pbxapi.Object{ID: "uses-off", Name: "uses-off", Kind: pbxapi.KindExtension, Number: "203", Extension: &pbxapi.Extension{OnNoAnswer: &pbxapi.Destination{Kind: pbxapi.KindVoicemail, ID: "off"}}},
	)
	problems := NewGraph(objects).Check()
	want := map[string]string{
		"loop here forever, at once":         "error",
		"no call reaches ivr":                "warning",
		"no inbound route":                   "warning",
		"which is disabled":                  "error",
		"extension 202":                      "warning", // bob without his phone
		"no outbound route is for emergency": "warning",
	}
	for fragment, severity := range want {
		found := false
		for _, p := range problems {
			if strings.Contains(p.Message, fragment) && p.Severity == severity {
				found = true
			}
		}
		if !found {
			t.Errorf("no %s with %q among:", severity, fragment)
			for _, p := range problems {
				t.Logf("  %s: %s", p.Severity, p.Message)
			}
		}
	}
	loops := 0
	for _, p := range problems {
		if strings.Contains(p.Message, "loop") {
			loops++
		}
	}
	if loops != 1 {
		t.Errorf("%d loops reported, want the one a→b→a once", loops)
	}
}
