package model

import (
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
)

// Pattern is a parsed dial pattern.
type Pattern struct {
	prefix, prepend string
	elements        []element
}

// element is one position of a pattern: a set of characters, or a
// wildcard ("." one or more, "!" zero or more) that ends it.
type element struct {
	set      string // the characters it takes
	wildcard byte   // 0, '.' or '!'
}

const (
	digits    = "0123456789"
	dialChars = "0123456789*#+"
)

// ParsePattern parses p: Prefix and Prepend are literal dial characters,
// Match is FreePBX's notation.
func ParsePattern(p pbxapi.DialPattern) (Pattern, error) {
	for what, literal := range map[string]string{"prefix": p.Prefix, "prepend": p.Prepend} {
		for _, c := range literal {
			if !strings.ContainsRune(dialChars, c) {
				return Pattern{}, invalid("%s %q: digits, *, # and +", what, literal)
			}
		}
	}
	if p.Match == "" {
		return Pattern{}, invalid("a dial pattern matches something")
	}
	pattern := Pattern{prefix: p.Prefix, prepend: p.Prepend}
	match := p.Match
	for i := 0; i < len(match); i++ {
		c := match[i]
		switch {
		case c == 'X' || c == 'x':
			pattern.elements = append(pattern.elements, element{set: digits})
		case c == 'Z' || c == 'z':
			pattern.elements = append(pattern.elements, element{set: digits[1:]})
		case c == 'N' || c == 'n':
			pattern.elements = append(pattern.elements, element{set: digits[2:]})
		case c == '.' || c == '!':
			if i != len(match)-1 {
				return Pattern{}, invalid("pattern %q: %q ends a pattern", match, c)
			}
			pattern.elements = append(pattern.elements, element{wildcard: c})
		case c == '[':
			end := strings.IndexByte(match[i:], ']')
			if end < 2 {
				return Pattern{}, invalid("pattern %q: a [set] is closed and not empty", match)
			}
			set, err := parseSet(match[i+1 : i+end])
			if err != nil {
				return Pattern{}, invalid("pattern %q: %v", match, err)
			}
			pattern.elements = append(pattern.elements, element{set: set})
			i += end
		case strings.IndexByte(dialChars, c) >= 0:
			pattern.elements = append(pattern.elements, element{set: string(c)})
		default:
			return Pattern{}, invalid("pattern %q: %q is not X, Z, N, [set], '.', '!', a digit, *, # or +", match, c)
		}
	}
	return pattern, nil
}

func parseSet(body string) (string, error) {
	var set strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		if strings.IndexByte(dialChars, c) < 0 {
			return "", invalid("%q in a set", c)
		}
		if i+2 < len(body) && body[i+1] == '-' {
			last := body[i+2]
			if c < '0' || c > '9' || last < c || last > '9' {
				return "", invalid("range %c-%c", c, last)
			}
			for d := c; d <= last; d++ {
				set.WriteByte(d)
			}
			i += 2
			continue
		}
		set.WriteByte(c)
	}
	return set.String(), nil
}

// Match says whether dialled matches, and what is sent if so: dialled less
// the prefix, the prepend before it.
func (thisRef Pattern) Match(dialled string) (string, bool) {
	rest, ok := strings.CutPrefix(dialled, thisRef.prefix)
	if !ok || !matchElements(thisRef.elements, rest) {
		return "", false
	}
	return thisRef.prepend + rest, true
}

func matchElements(elements []element, s string) bool {
	for i, e := range elements {
		switch e.wildcard {
		case '.':
			return len(s) > i
		case '!':
			return len(s) >= i
		}
		if i >= len(s) || strings.IndexByte(e.set, s[i]) < 0 {
			return false
		}
	}
	return len(s) == len(elements)
}

// MatchCaller says whether a caller's number matches pattern (Match only).
func MatchCaller(pattern, caller string) bool {
	p, err := ParsePattern(pbxapi.DialPattern{Match: pattern})
	if err != nil {
		return false
	}
	_, ok := p.Match(caller)
	return ok
}

// Open says whether s is open at t, and a few words on why.
func Open(s pbxapi.Schedule, t time.Time) (bool, string) {
	location, err := time.LoadLocation(s.TimeZone)
	if err != nil {
		return false, "its time zone does not load"
	}
	local := t.In(location)
	date := local.Format(time.DateOnly)
	for _, closed := range s.Closed {
		if closed.From <= date && date <= closed.To {
			why := "closed on " + date
			if closed.Name != "" {
				why += " (" + closed.Name + ")"
			}
			return false, why
		}
	}
	day := weekdays[local.Weekday()]
	now := local.Format("15:04")
	for _, hours := range s.Weekly {
		for _, open := range hours.Days {
			if open == day && hours.From <= now && now < hours.To {
				return true, "open " + day + " " + hours.From + "-" + hours.To + " " + s.TimeZone
			}
		}
	}
	return false, "outside the hours, " + day + " " + now + " " + s.TimeZone
}
