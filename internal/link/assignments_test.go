package link

import (
	"strings"
	"testing"

	"github.com/codemodify/comms-pbx/pbxapi"
)

func TestBlocks(t *testing.T) {
	got := strings.Join(Blocks([]string{"+12125550102", "+4420", "+12125550100", "+12125550101", "+12125550199", "+12125550200", "+12125550300"}), ", ")
	if want := "+4420, +12125550100..2, +12125550199..200, +12125550300"; got != want {
		t.Fatalf("blocks %q, want %q", got, want)
	}
}

func TestAssigned(t *testing.T) {
	var assignments []pbxapi.Assignment
	for _, key := range []string{"+12125550100", "+12125550101", "+12125550103", "+12125550105", "+12125550107", "+12125550109"} {
		assignments = append(assignments, pbxapi.Assignment{Kind: pbxapi.AssignDID, Key: key, TenantID: "acme"})
	}
	assignments = append(assignments, pbxapi.Assignment{Kind: pbxapi.AssignMAC, Key: "0004f2aabbcc", TenantID: "acme"},
		pbxapi.Assignment{Kind: pbxapi.AssignDID, Key: "+13105550000", TenantID: "globex"})
	got := Assigned(assignments, "acme")
	if want := "+12125550100..1, +12125550103, +12125550105, +12125550107, … (6 DIDs); 0004f2aabbcc (1 MAC)"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	if got := Assigned(assignments, "initech"); got != "none" {
		t.Fatalf("%q", got)
	}
}

func TestReach(t *testing.T) {
	for want, r := range map[string]pbxapi.Registration{
		"":          {},
		"12 ms":     {Status: pbxapi.StatusReachable, RoundTripMs: 12.4},
		"<1 ms":     {Status: pbxapi.StatusReachable, RoundTripMs: 0.3},
		"no answer": {Status: pbxapi.StatusUnreachable},
	} {
		if got := Reach(r); got != want {
			t.Errorf("%+v: %q, want %q", r, got, want)
		}
	}
}

func TestLength(t *testing.T) {
	if Length(42) != "0:42" || Length(125) != "2:05" {
		t.Fatal(Length(42), Length(125))
	}
}
