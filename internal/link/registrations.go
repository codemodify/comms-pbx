package link

import (
	"fmt"

	"github.com/codemodify/comms-pbx/pbxapi"
)

// Reach is a registration's status as the UIs show it: "12 ms" for a
// phone answering pbxd's OPTIONS, "no answer", or "" before pbxd asked.
func Reach(r pbxapi.Registration) string {
	switch r.Status {
	case pbxapi.StatusReachable:
		if r.RoundTripMs < 1 {
			return "<1 ms"
		}
		return fmt.Sprintf("%.0f ms", r.RoundTripMs)
	case pbxapi.StatusUnreachable:
		return "no answer"
	}
	return ""
}

// Length is a message's length as the UIs show it: "0:42".
func Length(seconds int) string { return fmt.Sprintf("%d:%02d", seconds/60, seconds%60) }
