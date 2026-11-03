package model

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/codemodify/comms-pbx/pbxapi"
)

// NormalizeAssignment is key as scope's claims spell it: a DID in E.164,
// a MAC in lowercase hex without separators.
func NormalizeAssignment(scope, key string) (string, error) {
	key = strings.TrimSpace(key)
	switch scope {
	case pbxapi.AssignDID:
		if !e164.MatchString(key) {
			return "", invalid("DID %q: E.164, +12125550100", key)
		}
		return key, nil
	case pbxapi.AssignMAC:
		mac, err := net.ParseMAC(key)
		if err != nil {
			return "", invalid("MAC %q", key)
		}
		return strings.ReplaceAll(mac.String(), ":", ""), nil
	}
	return "", invalid("assignment kind %q: did or mac", scope)
}

// ExpandDIDs are DIDs with the blocks among them expanded: "+12125550100..199"
// (the last digits replaced) or "+12125550100..+12125550199"; at most max.
func ExpandDIDs(list []string, max int) ([]string, error) {
	var keys []string
	for _, item := range list {
		item = strings.TrimSpace(item)
		first, last, isBlock := strings.Cut(item, "..")
		if isBlock && len(last) < len(first) {
			last = first[:len(first)-len(last)] + last
		}
		if !isBlock || first == last {
			if len(keys) == max {
				return nil, invalid("at most %d numbers at once", max)
			}
			keys = append(keys, first)
			continue
		}
		prefix := 0
		for prefix < len(first) && prefix < len(last) && first[prefix] == last[prefix] {
			prefix++
		}
		from, errFrom := strconv.ParseUint(first[prefix:], 10, 32)
		to, errTo := strconv.ParseUint(last[prefix:], 10, 32)
		if errFrom != nil || errTo != nil || len(first) != len(last) || to < from {
			return nil, invalid("block %q: +12125550100..199", item)
		}
		if to-from >= uint64(max-len(keys)) {
			return nil, invalid("at most %d numbers at once", max)
		}
		width := len(first) - prefix
		for n := from; n <= to; n++ {
			keys = append(keys, fmt.Sprintf("%s%0*d", first[:prefix], width, n))
		}
	}
	return keys, nil
}
