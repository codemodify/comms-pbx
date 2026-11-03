// Package guard is pbxd's own fail2ban (research §5): sources that fail
// to authenticate too often in a window are banned for a while, longer
// each time they come back; networks on the allow list never are. SIP
// asks it before reading a request from a source and tells it of every
// failed digest answer; the API's sign-in can too.
package guard

import (
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Settings are the guard's limits; zero values take the defaults.
type Settings struct {
	// Failures in Window ban a source (10 in 10 minutes by default).
	Failures int
	Window   time.Duration
	// Ban is the first ban's length (15 minutes), doubled at each ban that
	// follows within a day, up to MaxBan (a week).
	Ban, MaxBan time.Duration
	// Allow are the networks never banned: the office's, the carrier's.
	Allow []netip.Prefix
	// MaxSources bounds what is remembered; past it the oldest failures go.
	MaxSources int
}

// Ban is a banned source.
type Ban struct {
	Address netip.Addr
	Until   time.Time
	Reason  string
	Count   int // how many times it was banned within a day
}

type source struct {
	failures []time.Time
	until    time.Time
	reason   string
	bans     int
	lastBan  time.Time
}

// Guard keeps the failures and bans.
type Guard struct {
	mutex    sync.Mutex
	settings Settings
	sources  map[netip.Addr]*source
	now      func() time.Time
	// OnBan is told each new ban, outside the guard's lock.
	OnBan func(Ban)
}

// New is a guard with settings.
func New(settings Settings) *Guard {
	if settings.Failures <= 0 {
		settings.Failures = 10
	}
	if settings.Window <= 0 {
		settings.Window = 10 * time.Minute
	}
	if settings.Ban <= 0 {
		settings.Ban = 15 * time.Minute
	}
	if settings.MaxBan <= 0 {
		settings.MaxBan = 7 * 24 * time.Hour
	}
	if settings.MaxSources <= 0 {
		settings.MaxSources = 100_000
	}
	return &Guard{settings: settings, sources: map[netip.Addr]*source{}, now: time.Now}
}

func (thisRef *Guard) allowed(address netip.Addr) bool {
	return slices.ContainsFunc(thisRef.settings.Allow, func(p netip.Prefix) bool { return p.Contains(address) })
}

// Banned says whether address is banned now.
func (thisRef *Guard) Banned(address netip.Addr) bool {
	address = address.Unmap()
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	s := thisRef.sources[address]
	return s != nil && thisRef.now().Before(s.until)
}

// Failed counts a failure from address, banning it at the limit; it
// reports whether address is banned now.
func (thisRef *Guard) Failed(address netip.Addr, reason string) bool {
	address = address.Unmap()
	if thisRef.allowed(address) {
		return false
	}
	thisRef.mutex.Lock()
	now := thisRef.now()
	s := thisRef.sources[address]
	if s == nil {
		if len(thisRef.sources) >= thisRef.settings.MaxSources {
			thisRef.forgetOldest(now)
		}
		s = &source{}
		thisRef.sources[address] = s
	}
	if now.Before(s.until) {
		thisRef.mutex.Unlock()
		return true
	}
	cut := 0
	for cut < len(s.failures) && now.Sub(s.failures[cut]) > thisRef.settings.Window {
		cut++
	}
	s.failures = append(s.failures[cut:], now)
	if len(s.failures) < thisRef.settings.Failures {
		thisRef.mutex.Unlock()
		return false
	}
	if now.Sub(s.lastBan) > 24*time.Hour {
		s.bans = 0
	}
	length := thisRef.settings.Ban << min(s.bans, 20)
	length = min(length, thisRef.settings.MaxBan)
	s.bans++
	s.lastBan, s.until, s.reason, s.failures = now, now.Add(length), reason, nil
	ban := Ban{Address: address, Until: s.until, Reason: reason, Count: s.bans}
	onBan := thisRef.OnBan
	thisRef.mutex.Unlock()
	if onBan != nil {
		onBan(ban)
	}
	return true
}

// Succeeded clears address's failures: a phone that mistyped once is not
// held to it.
func (thisRef *Guard) Succeeded(address netip.Addr) {
	address = address.Unmap()
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	if s := thisRef.sources[address]; s != nil {
		s.failures = nil
	}
}

// Unban lifts address's ban.
func (thisRef *Guard) Unban(address netip.Addr) {
	address = address.Unmap()
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	delete(thisRef.sources, address)
}

// Bans are the bans in force, the latest first.
func (thisRef *Guard) Bans() []Ban {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	now := thisRef.now()
	var bans []Ban
	for address, s := range thisRef.sources {
		if now.Before(s.until) {
			bans = append(bans, Ban{Address: address, Until: s.until, Reason: s.reason, Count: s.bans})
		}
	}
	slices.SortFunc(bans, func(a, b Ban) int { return b.Until.Compare(a.Until) })
	return bans
}

// forgetOldest drops the sources neither banned nor failing lately, or
// else the one whose last failure is oldest.
func (thisRef *Guard) forgetOldest(now time.Time) {
	var oldest netip.Addr
	var at time.Time
	for address, s := range thisRef.sources {
		if now.Before(s.until) {
			continue
		}
		last := s.lastBan
		if n := len(s.failures); n > 0 {
			last = s.failures[n-1]
		}
		if now.Sub(last) > thisRef.settings.Window {
			delete(thisRef.sources, address)
			continue
		}
		if at.IsZero() || last.Before(at) {
			oldest, at = address, last
		}
	}
	if len(thisRef.sources) >= thisRef.settings.MaxSources && oldest.IsValid() {
		delete(thisRef.sources, oldest)
	}
}
