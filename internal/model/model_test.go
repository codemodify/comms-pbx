package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/model/modeltest"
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
	// why, and when it changes
	if _, why := Open(s, time.Date(2026, 11, 3, 10, 0, 0, 0, ny)); why != "open tue 09:00-17:30 America/New_York; closes tue 2026-11-03 17:30" {
		t.Errorf("why %q", why)
	}
	if _, why := Open(s, time.Date(2026, 12, 24, 12, 0, 0, 0, ny)); !strings.HasPrefix(why, "closed on 2026-12-24 (") || !strings.HasSuffix(why, "; opens mon 2026-12-28 09:00") {
		t.Errorf("why %q", why)
	}

	// hours past midnight; and across the night clocks go back
	night := pbxapi.Schedule{TimeZone: "America/New_York", Weekly: []pbxapi.WeeklyHours{{Days: []string{"sat"}, From: "22:00", To: "06:00"}}}
	if err := normalizeSchedule(&night); err != nil {
		t.Fatal(err)
	}
	for at, want := range map[time.Time]bool{
		time.Date(2026, 10, 31, 23, 0, 0, 0, ny): true,  // Saturday night
		time.Date(2026, 11, 1, 5, 30, 0, 0, ny):  true,  // Sunday morning, after DST ended at 02:00
		time.Date(2026, 11, 1, 6, 0, 0, 0, ny):   false, // the night's end
		time.Date(2026, 11, 1, 23, 0, 0, 0, ny):  false, // Sunday night
	} {
		if open, why := Open(night, at); open != want {
			t.Errorf("night at %v: %v (%s), want %v", at, open, why, want)
		}
	}

	for _, bad := range []pbxapi.Schedule{
		{TimeZone: "Mars/Olympus", Weekly: s.Weekly},
		{TimeZone: "UTC"},
		{TimeZone: "UTC", Weekly: []pbxapi.WeeklyHours{{Days: []string{"mon"}, From: "24:00", To: "09:00"}}},
		{TimeZone: "UTC", Weekly: []pbxapi.WeeklyHours{{Days: []string{"mon"}, From: "9:00", To: "17:00"}}},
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

func TestCheck(t *testing.T) {
	g := NewGraph(modeltest.Office())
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
