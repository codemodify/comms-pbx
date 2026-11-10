package sipserver

import (
	"context"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codemodify/comms-pbx/internal/guard"
	"github.com/codemodify/comms-pbx/internal/registrar"
	"github.com/codemodify/comms-pbx/pbxapi"
	sip "goframework.io/networking-sip"
	"goframework.io/networking-sip/siptest"
)

const (
	pbxAddress = "192.0.2.1"
	secret     = "correct horse battery"
)

type world struct {
	t        *testing.T
	network  *siptest.Network
	server   *Server
	location *registrar.Location
	guard    *guard.Guard
	mutex    sync.Mutex
	changes  []string
}

// newWorld is pbxd's SIP side on siptest's network, with tenant acme's
// devices alice201 (any digest), bob202 (MD5 alone) and carol203 (from
// 10.0.0.0/8 alone).
func newWorld(t *testing.T) *world { return newWorldWith(t, nil) }

// newWorldWith is newWorld with its settings changed by change.
func newWorldWith(t *testing.T, change func(*Settings)) *world {
	w := &world{t: t, network: siptest.NewNetwork(), location: registrar.NewLocation(),
		guard: guard.New(guard.Settings{Failures: 3})}
	directory := registrar.NewDirectory()
	device := func(id, username, digest string, allow ...string) pbxapi.Object {
		return pbxapi.Object{ID: id, TenantID: "t-acme", Kind: pbxapi.KindDevice,
			Device: &pbxapi.Device{ExtensionID: "e-" + id, Username: username, Secret: secret, Digest: digest, AllowFrom: allow, MaxContacts: 2}}
	}
	directory.Load("t-acme", "acme", []pbxapi.Object{device("d1", "alice201", ""), device("d2", "bob202", pbxapi.DigestMD5), device("d3", "carol203", "", "10.0.0.0/8"), device("d4", "dave204", ""), provider()})
	settings := Settings{
		Listen:    []string{"udp://:5060", "tcp://:5060"},
		Domains:   registrar.Domains{Base: "pbx.example.com"},
		Directory: directory, Location: w.location, Guard: w.guard,
		Qualify: -1,
		Network: w.network.Host(pbxAddress),
		Changed: func(tenantID string) {
			w.mutex.Lock()
			defer w.mutex.Unlock()
			w.changes = append(w.changes, tenantID)
		},
	}
	if change != nil {
		change(&settings)
	}
	server, err := Start(settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	w.server = server
	return w
}

// phone is a phone at address with a user of acme's domain, sending
// everything to pbxd over transport.
func (thisRef *world) phone(address, user, password, transport string, observe func(sip.Event)) *siptest.Phone {
	phone, err := siptest.NewPhone(thisRef.network, address, siptest.PhoneSettings{
		AOR: "sip:" + user + "@acme.pbx.example.com", Password: password,
		Listen: []string{transport + "://:5060"}, Proxy: transport + "://" + pbxAddress + ":5060", Observe: observe,
	})
	if err != nil {
		thisRef.t.Fatal(err)
	}
	thisRef.t.Cleanup(func() { phone.Stack.Close() })
	return phone
}

func (thisRef *world) register(phone *siptest.Phone, expires time.Duration) int {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	response, err := phone.Register(ctx, "sip:acme.pbx.example.com", expires)
	if response == nil {
		thisRef.t.Logf("register: %v", err)
		return 0
	}
	return response.StatusCode
}

func TestRegister(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		alice := w.phone("192.0.2.10", "alice201", secret, "udp", nil)
		if status := w.register(alice, time.Hour); status != 200 {
			t.Fatalf("alice registering: %d", status)
		}
		bindings := w.location.Device("d1")
		if len(bindings) != 1 || bindings[0].Source != netip.MustParseAddrPort("192.0.2.10:5060") || bindings[0].Transport != "udp" ||
			bindings[0].TenantID != "t-acme" || bindings[0].ExtensionID != "e-d1" || !strings.Contains(bindings[0].Contact, "alice201@") {
			t.Fatalf("alice's bindings: %+v", bindings)
		}
		synctest.Wait()
		w.mutex.Lock()
		if len(w.changes) != 1 || w.changes[0] != "t-acme" {
			t.Fatalf("changes told: %v", w.changes)
		}
		w.mutex.Unlock()

		// over TCP too, the binding kept with its connection
		alice2 := w.phone("192.0.2.11", "alice201", secret, "tcp", nil)
		if status := w.register(alice2, time.Hour); status != 200 {
			t.Fatalf("alice over TCP: %d", status)
		}
		if bindings := w.location.Device("d1"); len(bindings) != 2 || bindings[1].Transport != "tcp" {
			t.Fatalf("alice's two phones: %+v", bindings)
		}
		// the connection gone, its binding goes: the phone cannot be reached
		alice2.Stack.Close()
		synctest.Wait()
		if bindings := w.location.Device("d1"); len(bindings) != 1 || bindings[0].Transport != "udp" {
			t.Fatalf("after the TCP phone left: %+v", bindings)
		}

		// too short an interval
		if status := w.register(alice, 30*time.Second); status != 423 {
			t.Fatalf("30 s: %d, want 423", status)
		}
		// unregistered
		if status := w.register(alice, 0); status != 200 {
			t.Fatalf("unregistering: %d", status)
		}
		if bindings := w.location.Device("d1"); len(bindings) != 0 {
			t.Fatalf("after unregistering: %+v", bindings)
		}
	})
}

func TestRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		// carol may register from 10.0.0.0/8 alone
		carol := w.phone("192.0.2.12", "carol203", secret, "udp", nil)
		if status := w.register(carol, time.Hour); status != 403 {
			t.Fatalf("carol from elsewhere: %d", status)
		}
		// a domain no tenant has
		stranger, err := siptest.NewPhone(w.network, "192.0.2.13", siptest.PhoneSettings{AOR: "sip:x@evil.example.org", Password: secret, Proxy: "udp://" + pbxAddress + ":5060"})
		if err != nil {
			t.Fatal(err)
		}
		defer stranger.Stack.Close()
		ctx := context.Background()
		if response, _ := stranger.Register(ctx, "sip:evil.example.org", time.Hour); response == nil || response.StatusCode != 404 {
			t.Fatalf("another domain: %v", response)
		}
		// alice's password, but bob's address of record
		mallory, err := siptest.NewPhone(w.network, "192.0.2.14", siptest.PhoneSettings{AOR: "sip:alice201@acme.pbx.example.com", Password: secret, Proxy: "udp://" + pbxAddress + ":5060"})
		if err != nil {
			t.Fatal(err)
		}
		defer mallory.Stack.Close()
		request := sip.NewRequest(sip.REGISTER, sip.MustParseURI("sip:acme.pbx.example.com"))
		request.Header.Add("From", "<sip:alice201@acme.pbx.example.com>;tag=1")
		request.Header.Add("To", "<sip:bob202@acme.pbx.example.com>")
		request.Header.Add("Contact", "<sip:bob202@192.0.2.14:5060>")
		if status := transact(t, mallory, request); status != 403 {
			t.Fatalf("alice registering bob's address: %d", status)
		}
		if len(w.location.Device("d2")) != 0 {
			t.Fatal("bob's address bound by alice")
		}

		// a calling scanner, password guessed: banned at the third wrong
		// answer, then not answered at all
		guesser := w.phone("198.51.100.7", "alice201", "123456789012", "udp", nil)
		for range 3 {
			if status := w.register(guesser, time.Hour); status != 401 {
				t.Fatalf("a wrong password: %d", status)
			}
		}
		if !w.guard.Banned(netip.MustParseAddr("198.51.100.7")) {
			t.Fatal("the guesser is not banned")
		}
		if status := w.register(guesser, time.Hour); status != 0 {
			t.Fatalf("a banned source answered %d", status)
		}
		// others still served
		alice := w.phone("192.0.2.10", "alice201", secret, "udp", nil)
		if status := w.register(alice, time.Hour); status != 200 {
			t.Fatalf("alice after the ban: %d", status)
		}
	})
}

// transact sends a request from phone, its challenge answered, and gives
// the final status.
func transact(t *testing.T, phone *siptest.Phone, request *sip.Request) int {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client := phone.DialogSettings().Credentials
	for attempt := 0; ; attempt++ {
		transaction, err := phone.Stack.Request(ctx, request.Clone(), sip.Next("udp://"+pbxAddress+":5060"))
		if err != nil {
			t.Fatal(err)
		}
		response, err := transaction.Wait(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != 401 || attempt > 0 || client == nil {
			return response.StatusCode
		}
		if request, err = client.Authorize(request, response); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDigestChoice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		challenges := func(user string) []string {
			var mutex sync.Mutex
			var seen []string
			phone := w.phone("192.0.2.20", user, secret, "udp", func(event sip.Event) {
				if response, ok := event.Message.(*sip.Response); ok && event.Kind == sip.Received && response.StatusCode == 401 {
					mutex.Lock()
					seen = append(seen, response.Header.Values("WWW-Authenticate")...)
					mutex.Unlock()
				}
			})
			if status := w.register(phone, time.Hour); status != 200 {
				t.Fatalf("%s registering: %d", user, status)
			}
			phone.Stack.Close()
			mutex.Lock()
			defer mutex.Unlock()
			return seen
		}
		if seen := challenges("alice201"); len(seen) != 2 || !strings.Contains(seen[0], "SHA-256") || !strings.Contains(seen[1], "MD5") {
			t.Fatalf("alice's challenges: %q", seen)
		}
		if seen := challenges("bob202"); len(seen) != 1 || !strings.Contains(seen[0], "MD5") {
			t.Fatalf("bob's challenges (MD5 alone): %q", seen)
		}
	})
}

func TestQualify(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		alice := w.phone("192.0.2.10", "alice201", secret, "udp", nil)
		if status := w.register(alice, time.Hour); status != 200 {
			t.Fatalf("alice registering: %d", status)
		}
		w.server.QualifyAll(context.Background())
		if b := w.location.Device("d1"); len(b) != 1 || !b[0].Reachable || b[0].Qualified.IsZero() {
			t.Fatalf("after qualifying: %+v", b)
		}
		// the phone gone without a word: no answer to OPTIONS
		alice.Stack.Close()
		w.server.QualifyAll(context.Background())
		if b := w.location.Device("d1"); len(b) != 1 || b[0].Reachable {
			t.Fatalf("a phone gone, qualified: %+v", b)
		}
	})
}

func TestCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		alice := w.phone("192.0.2.10", "alice201", secret, "udp", nil)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		invitation, err := alice.Call(ctx, "sip:202@acme.pbx.example.com")
		if err != nil {
			t.Fatal(err)
		}
		_, response, err := invitation.Wait(ctx)
		if response == nil || response.StatusCode != 480 {
			t.Fatalf("a call before milestone 4: %v, %v", response, err)
		}
	})
}
