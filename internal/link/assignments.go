package link

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/codemodify/comms-pbx/pbxapi"
)

// Blocks are numbers with the runs among them folded into blocks, as
// Tenants.Assign takes them: "+12125550100..199".
func Blocks(numbers []string) []string {
	numbers = slices.Clone(numbers)
	slices.SortFunc(numbers, func(a, b string) int { return cmpLength(a, b) })
	var blocks []string
	for i := 0; i < len(numbers); {
		j := i
		for j+1 < len(numbers) && next(numbers[j], numbers[j+1]) {
			j++
		}
		if j == i {
			blocks = append(blocks, numbers[i])
		} else {
			first, last := numbers[i], numbers[j]
			prefix := 0
			for first[prefix] == last[prefix] {
				prefix++
			}
			blocks = append(blocks, first+".."+last[prefix:])
		}
		i = j + 1
	}
	return blocks
}

// cmpLength orders the shorter first, then by text: numbers of one length
// in numeric order.
func cmpLength(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

// next says whether b is a's number plus one, of the same length.
func next(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	x, errA := strconv.ParseUint(strings.TrimPrefix(a, "+"), 10, 64)
	y, errB := strconv.ParseUint(strings.TrimPrefix(b, "+"), 10, 64)
	return errA == nil && errB == nil && y == x+1
}

// Assigned says what is assigned to tenantID among assignments: "+12125550100..109,
// +13105550000 (11 DIDs); 0004f2aabbcc (1 MAC)", the first few blocks of each.
func Assigned(assignments []pbxapi.Assignment, tenantID string) string {
	keys := map[string][]string{}
	for _, a := range assignments {
		if a.TenantID == tenantID {
			keys[a.Kind] = append(keys[a.Kind], a.Key)
		}
	}
	var parts []string
	for _, kind := range []string{pbxapi.AssignDID, pbxapi.AssignMAC} {
		if len(keys[kind]) == 0 {
			continue
		}
		blocks := keys[kind]
		if kind == pbxapi.AssignDID {
			blocks = Blocks(blocks)
		}
		shown := strings.Join(blocks[:min(len(blocks), 4)], ", ")
		if len(blocks) > 4 {
			shown += ", …"
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", shown, Count(len(keys[kind]), strings.ToUpper(kind))))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, "; ")
}

// Count is "1 DID", "11 DIDs".
func Count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// Assign makes a form's changes to a tenant's assignments: each argument a
// list of keys, comma separated, DIDs' blocks among them; empty for none.
func Assign(ctx context.Context, tenants pbxapi.Tenants, tenantID, dids, macs, undids, unmacs string) error {
	for _, change := range []struct {
		kind, keys string
		take       bool
	}{{pbxapi.AssignDID, undids, true}, {pbxapi.AssignMAC, unmacs, true}, {pbxapi.AssignDID, dids, false}, {pbxapi.AssignMAC, macs, false}} {
		var keys []string
		for _, key := range strings.Split(change.keys, ",") {
			if key = strings.TrimSpace(key); key != "" {
				keys = append(keys, key)
			}
		}
		if len(keys) == 0 {
			continue
		}
		in := pbxapi.AssignInput{TenantID: tenantID, Kind: change.kind, Keys: keys}
		var err error
		if change.take {
			in.TenantID = ""
			err = tenants.Unassign(ctx, in)
		} else {
			_, err = tenants.Assign(ctx, in)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
