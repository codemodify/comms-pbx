package registrar

import (
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
)

func TestDomains(t *testing.T) {
	d := Domains{Base: "pbx.example.com"}
	for domain, want := range map[string]string{"acme.pbx.example.com": "acme", "ACME.PBX.example.com.": "acme", "acme.pbx.example.com:5061": "acme"} {
		if got, err := d.Tenant(domain); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", domain, got, err, want)
		}
	}
	for _, domain := range []string{"pbx.example.com", "a.b.pbx.example.com", "evil.com", "203.0.113.5"} {
		if _, err := d.Tenant(domain); !errors.Is(err, ErrUnknownDomain) {
			t.Errorf("%q: %v, want unknown", domain, err)
		}
	}
	d.Default = "solo"
	if got, _ := d.Tenant("203.0.113.5:5060"); got != "solo" {
		t.Errorf("an address with a default tenant: %q", got)
	}
}

func TestDirectory(t *testing.T) {
	dir := NewDirectory()
	dir.Load("acme", "acme", []pbxapi.Object{
		{ID: "d1", TenantID: "acme", Kind: pbxapi.KindDevice, Device: &pbxapi.Device{ExtensionID: "e1", Username: "Alice201", Secret: "s1", AllowFrom: []string{"10.0.0.0/8"}}},
		{ID: "d2", TenantID: "acme", Kind: pbxapi.KindDevice, Disabled: true, Device: &pbxapi.Device{ExtensionID: "e2", Username: "bob", Secret: "s2"}},
		{ID: "x", TenantID: "acme", Kind: pbxapi.KindExtension, Extension: &pbxapi.Extension{}},
	})
	dir.Load("globex", "globex", []pbxapi.Object{{ID: "d3", TenantID: "globex", Kind: pbxapi.KindDevice, Device: &pbxapi.Device{ExtensionID: "e3", Username: "alice201", Secret: "s3"}}})
	c, err := dir.Lookup("acme", "alice201")
	if err != nil || c.Secret != "s1" || c.DeviceID != "d1" || c.MaxContacts != 1 {
		t.Fatalf("acme alice201 = %+v, %v", c, err)
	}
	if !c.Allows(netip.MustParseAddr("10.1.2.3")) || c.Allows(netip.MustParseAddr("192.0.2.1")) || !c.Allows(netip.MustParseAddr("::ffff:10.0.0.1")) {
		t.Fatal("AllowFrom")
	}
	if c, _ := dir.Lookup("globex", "ALICE201"); c.Secret != "s3" {
		t.Fatal("globex's alice201 is another device")
	}
	if _, err := dir.Lookup("acme", "bob"); !errors.Is(err, ErrUnknownUser) {
		t.Fatal("a disabled device has credentials")
	}
	dir.Forget("acme")
	if _, err := dir.Lookup("acme", "alice201"); !errors.Is(err, ErrUnknownUser) {
		t.Fatal("a forgotten tenant's device has credentials")
	}
	if _, err := dir.Lookup("globex", "alice201"); err != nil {
		t.Fatal("forgetting acme forgot globex")
	}
}

func TestLocation(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	l := NewLocation()
	l.now = func() time.Time { return now }
	b := func(contact, instance string, regID int, expires time.Duration) Binding {
		return Binding{TenantID: "acme", DeviceID: "d1", ExtensionID: "e1", Contact: contact, Flow: "f-" + contact, Transport: "tcp",
			InstanceID: instance, RegID: regID, Expires: now.Add(expires)}
	}
	l.Register(b("sip:a@10.0.0.2", "", 0, time.Hour), 2)
	now = now.Add(time.Second)
	l.Register(b("sip:a@10.0.0.3", "", 0, time.Hour), 2)
	now = now.Add(time.Second)
	got := l.Register(b("sip:a@10.0.0.4", "", 0, time.Hour), 2) // over max 2: the oldest goes
	if len(got) != 2 || got[0].Contact != "sip:a@10.0.0.3" || got[1].Contact != "sip:a@10.0.0.4" {
		t.Fatalf("over max: %+v", got)
	}
	// an instance and reg-id replace their binding, whatever its contact
	l.Unregister("d1")
	l.Register(b("sip:a@10.0.0.5", "<urn:uuid:1>", 1, time.Hour), 5)
	got = l.Register(b("sip:a@192.0.2.9", "<urn:uuid:1>", 1, time.Hour), 5)
	if len(got) != 1 || got[0].Contact != "sip:a@192.0.2.9" {
		t.Fatalf("instance: %+v", got)
	}
	// expires 0 removes; the flow's end removes; expiry removes
	l.Register(b("sip:a@10.0.0.6", "", 0, time.Hour), 5)
	if got := l.Register(b("sip:a@10.0.0.6", "", 0, 0), 5); len(got) != 1 {
		t.Fatalf("expires 0: %+v", got)
	}
	l.FlowClosed("f-sip:a@192.0.2.9")
	if got := l.Extension("e1"); len(got) != 0 {
		t.Fatalf("after its flow closed: %+v", got)
	}
	l.Register(b("sip:a@10.0.0.7", "", 0, time.Minute), 5)
	if len(l.Tenant("acme")) != 1 {
		t.Fatal("tenant's bindings")
	}
	now = now.Add(2 * time.Minute)
	l.Expire()
	if len(l.Device("d1")) != 0 {
		t.Fatal("an expired binding stayed")
	}
}

func TestQualified(t *testing.T) {
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	l := NewLocation()
	l.now = func() time.Time { return now }
	b := Binding{TenantID: "acme", DeviceID: "d1", Contact: "sip:a@192.0.2.10", Flow: "f1", Transport: "tcp", Expires: now.Add(time.Hour)}
	l.Register(b, 1)
	if !l.Qualified("d1", b.Contact, true, 20*time.Millisecond) || l.Qualified("d1", b.Contact, true, 30*time.Millisecond) {
		t.Fatal("Qualified's change: the first answer is one, the same again is not")
	}
	// a refresh over the same flow keeps what qualifying found
	b.Expires = now.Add(2 * time.Hour)
	if got := l.Register(b, 1); !got[0].Reachable || got[0].RoundTrip != 30*time.Millisecond {
		t.Fatalf("refreshed: %+v", got[0])
	}
	if !l.Qualified("d1", b.Contact, false, 0) {
		t.Fatal("reachable to not: a change")
	}
	if all := l.All(); len(all) != 1 || all[0].Reachable {
		t.Fatalf("All: %+v", all)
	}
	if tenants := l.FlowClosed("f1"); len(tenants) != 1 || tenants[0] != "acme" || len(l.Device("d1")) != 0 {
		t.Fatalf("FlowClosed: %v, %+v", tenants, l.Device("d1"))
	}
	l.Register(Binding{TenantID: "globex", DeviceID: "d2", Contact: "sip:b@192.0.2.11", Expires: now.Add(time.Minute)}, 1)
	now = now.Add(2 * time.Minute)
	if tenants := l.Expire(); len(tenants) != 1 || tenants[0] != "globex" {
		t.Fatalf("Expire: %v", tenants)
	}
	if tenants := l.Expire(); len(tenants) != 0 {
		t.Fatalf("Expire again: %v", tenants)
	}
}

func TestDirectoryTenants(t *testing.T) {
	dir := NewDirectory()
	dir.Load("t1", "Acme", nil)
	if id, ok := dir.Tenant("acme"); !ok || id != "t1" {
		t.Fatalf("acme: %q, %v", id, ok)
	}
	dir.Load("t1", "acme2", nil) // a slug changed
	if _, ok := dir.Tenant("acme"); ok {
		t.Fatal("the old slug kept")
	}
	dir.Forget("t1")
	if _, ok := dir.Tenant("acme2"); ok {
		t.Fatal("a forgotten tenant's slug kept")
	}
}
