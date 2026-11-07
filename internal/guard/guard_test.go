package guard

import (
	"net/netip"
	"testing"
	"testing/synctest"
	"time"
)

func TestBanAfterFailuresInWindow(t *testing.T) {
	now := time.Date(2026, 11, 3, 3, 0, 0, 0, time.UTC)
	g := New(Settings{Failures: 3, Window: time.Minute, Ban: 10 * time.Minute, Allow: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}})
	g.now = func() time.Time { return now }
	var bans []Ban
	g.OnBan = func(b Ban) { bans = append(bans, b) }
	scanner := netip.MustParseAddr("198.51.100.7")

	g.Failed(scanner, "REGISTER 401")
	now = now.Add(2 * time.Minute) // the first failure leaves the window
	g.Failed(scanner, "REGISTER 401")
	if g.Failed(scanner, "REGISTER 401") || g.Banned(scanner) {
		t.Fatal("banned with two failures in the window")
	}
	if !g.Failed(scanner, "REGISTER 401") || !g.Banned(netip.MustParseAddr("::ffff:198.51.100.7")) {
		t.Fatal("not banned at the third failure in the window")
	}
	if len(bans) != 1 || bans[0].Until != now.Add(10*time.Minute) {
		t.Fatalf("bans %+v", bans)
	}
	// the second ban within a day is twice as long
	now = now.Add(11 * time.Minute)
	if g.Banned(scanner) {
		t.Fatal("still banned after the ban")
	}
	for range 3 {
		g.Failed(scanner, "INVITE 407")
	}
	if b := g.Bans(); len(b) != 1 || b[0].Until != now.Add(20*time.Minute) || b[0].Count != 2 {
		t.Fatalf("second ban %+v", b)
	}
	g.Unban(scanner)
	if g.Banned(scanner) || len(g.Bans()) != 0 {
		t.Fatal("unban")
	}
	// the allow list is never banned; a success forgives
	office := netip.MustParseAddr("10.1.1.1")
	for range 10 {
		g.Failed(office, "x")
	}
	if g.Banned(office) {
		t.Fatal("an allowed network banned")
	}
	phone := netip.MustParseAddr("203.0.113.1")
	g.Failed(phone, "x")
	g.Failed(phone, "x")
	g.Succeeded(phone)
	g.Failed(phone, "x")
	if g.Banned(phone) {
		t.Fatal("a success did not forgive")
	}
}

func TestBounded(t *testing.T) {
	g := New(Settings{Failures: 100, MaxSources: 50})
	for i := range 1000 {
		g.Failed(netip.AddrFrom4([4]byte{198, 51, byte(i >> 8), byte(i)}), "flood")
	}
	if len(g.sources) > 50 {
		t.Fatalf("%d sources kept, at most 50", len(g.sources))
	}
}

func TestAdmit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		office := netip.MustParsePrefix("10.0.0.0/8")
		g := New(Settings{Rate: 10, Burst: 5, Failures: 1, Allow: []netip.Prefix{office}})
		flood, phone, desk := netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("10.1.2.3")
		admitted := 0
		for range 50 {
			if g.Admit(flood) {
				admitted++
			}
		}
		if admitted != 5 {
			t.Fatalf("a burst of 50 at once: %d admitted, want the burst of 5", admitted)
		}
		if !g.Admit(phone) {
			t.Fatal("another source held to the flood's rate")
		}
		time.Sleep(time.Second)
		if !g.Admit(flood) {
			t.Fatal("the rate refilled a second later, and refused")
		}
		for range 50 {
			if !g.Admit(desk) {
				t.Fatal("an allowed network limited")
			}
		}
		g.Failed(phone, "a wrong password")
		if g.Admit(phone) {
			t.Fatal("a banned source admitted")
		}
	})
}
