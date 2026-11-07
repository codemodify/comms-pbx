// Package guard is pbxd's own fail2ban (research §5): sources that fail
// to authenticate too often in a window are banned for a while, longer
// each time they come back, and each source's messages are limited to a
// rate; networks on the allow list are never banned or limited. SIP asks
// it before reading a message from a source and tells it of every failed
// digest answer; the API's sign-in can too.
package guard

import (
	"net/netip"
	"slices"
	"sync"
	"time"

	"goframework.io/resilience"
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
	// Rate is the messages a second each source may send, in bursts of up
	// to Burst (20 and 100 by default: a phone registering, subscribing and
	// calling stays far below); past it messages are dropped.
	Rate  float64
	Burst int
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

// Guard keeps the failures, bans and rates.
type Guard struct {
	mutex    sync.Mutex
	settings Settings
	sources  map[netip.Addr]*source
	rates    map[netip.Addr]*resilience.Limiter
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
	if settings.Rate <= 0 {
		settings.Rate = 20
	}
	if settings.Burst <= 0 {
		settings.Burst = 100
	}
	return &Guard{settings: settings, sources: map[netip.Addr]*source{}, rates: map[netip.Addr]*resilience.Limiter{}, now: time.Now}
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

// Admit says whether a message from address is read: the source is not
// banned and within its rate.
func (thisRef *Guard) Admit(address netip.Addr) bool {
	address = address.Unmap()
	if thisRef.allowed(address) {
		return true
	}
	thisRef.mutex.Lock()
	if s := thisRef.sources[address]; s != nil && thisRef.now().Before(s.until) {
		thisRef.mutex.Unlock()
		return false
	}
	limiter := thisRef.rates[address]
	if limiter == nil {
		if len(thisRef.rates) >= thisRef.settings.MaxSources {
			thisRef.forgetIdle()
		}
		limiter = resilience.NewLimiter(thisRef.settings.Rate, thisRef.settings.Burst)
		thisRef.rates[address] = limiter
	}
	thisRef.mutex.Unlock()
	return limiter.Allow()
}

// forgetIdle drops the limiters of sources quiet long enough to have their
// whole burst again, or else one at random.
func (thisRef *Guard) forgetIdle() {
	for address, limiter := range thisRef.rates {
		if limiter.Tokens() >= float64(thisRef.settings.Burst) {
			delete(thisRef.rates, address)
		}
	}
	for address := range thisRef.rates {
		if len(thisRef.rates) < thisRef.settings.MaxSources {
			break
		}
		delete(thisRef.rates, address)
	}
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
