// Package modeltest holds configurations for tests.
package modeltest

import "github.com/codemodify/comms-pbx/pbxapi"

// Office is a small company's PBX, every object's ID its name: a trunk,
// two DIDs, business hours in New York with Christmas closed, an IVR,
// a sales ring group, three extensions with phones (Bob's class of service
// domestic only), voicemail, and US, international and emergency routes.
func Office() []pbxapi.Object {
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
	return objects
}
