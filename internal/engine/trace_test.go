package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/internal/model/modeltest"
	"github.com/codemodify/comms-pbx/pbxapi"
)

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
	g := model.NewGraph(modeltest.Office())
	for _, c := range cases {
		trace := Trace(g, c.in)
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

func TestForwardKeepsTheClassOfService(t *testing.T) {
	g := model.NewGraph(modeltest.Office())
	bob := g.ByID["bob"] // domestic only
	bob.Extension.ForwardAlways = "9011493012345"
	for _, in := range []pbxapi.TraceInput{{ExtensionID: "bob", To: "202"}, {ExtensionID: "alice", To: "202"}} {
		trace := Trace(g, in)
		if trace.End != "error" || !strings.Contains(trace.Steps[len(trace.Steps)-1].Detail, "does not allow international") {
			t.Fatalf("bob's forward abroad from %s: %s %+v", in.ExtensionID, trace.End, trace.Steps)
		}
	}
	bob.Extension.ForwardAlways = "92125550142" // national: allowed
	if trace := Trace(g, pbxapi.TraceInput{ExtensionID: "alice", To: "202"}); trace.End != "external" {
		t.Fatalf("bob's national forward: %s", trace.End)
	}
}

func TestTraceForwardAndDND(t *testing.T) {
	g := model.NewGraph(modeltest.Office())
	alice := g.ByID["alice"]
	alice.Extension.ForwardAlways = "92125550142"
	trace := Trace(g, pbxapi.TraceInput{To: "+12125550101"})
	if trace.End != "external" {
		t.Fatalf("forwarded: %+v", trace)
	}
	alice.Extension.ForwardAlways, alice.Extension.DND = "", true
	trace = Trace(g, pbxapi.TraceInput{To: "+12125550101", Answer: true})
	if trace.End != "voicemail" {
		t.Fatalf("DND: %+v", trace)
	}
	alice.Extension.DND, alice.Extension.ForwardAlways = false, "202" // an internal number
	trace = Trace(g, pbxapi.TraceInput{To: "+12125550101", Answer: true})
	if trace.End != "answered" || !strings.Contains(trace.Steps[len(trace.Steps)-1].Detail, "202") {
		t.Fatalf("forwarded inside: %+v", trace)
	}
}
