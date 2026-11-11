package sipserver

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/internal/media"
	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/internal/registrar"
	"github.com/codemodify/comms-pbx/pbxapi"
	email "goframework.io/codecs-text-email"
	sip "goframework.io/networking-sip"
	"goframework.io/networking-sip/dialog"
	"goframework.io/networking-sip/siptest"
)

// office is acme's extensions: 201 alice (device d1), 202 bob (d2), 203
// carol with voicemail and no phone; each rings 2 s.
func office() []pbxapi.Object {
	extension := func(id, number, name, voicemail string) pbxapi.Object {
		return pbxapi.Object{ID: id, TenantID: "t-acme", Kind: pbxapi.KindExtension, Number: number, Name: name,
			Extension: &pbxapi.Extension{RingSeconds: 2, VoicemailID: voicemail, OutboundCallerID: "+12125550101"}}
	}
	return []pbxapi.Object{
		provider(),
		{ID: "did-1", TenantID: "t-acme", Kind: pbxapi.KindDID, Number: "+12125550100", DID: &pbxapi.DID{TrunkID: "trunk-1"}},
		{ID: "in-1", TenantID: "t-acme", Kind: pbxapi.KindInbound, Name: "main", Inbound: &pbxapi.InboundRoute{DIDID: "did-1", Destination: pbxapi.Destination{Kind: pbxapi.KindExtension, ID: "e-d2"}}},
		{ID: "out-1", TenantID: "t-acme", Kind: pbxapi.KindOutbound, Name: "national", Outbound: &pbxapi.OutboundRoute{
			Patterns: []pbxapi.DialPattern{{Prefix: "9", Match: "NXXNXXXXXX", Prepend: "+1"}}, TrunkIDs: []string{"trunk-1"}, Category: pbxapi.CategoryNational}},
		extension("e-d1", "201", "Alice", ""), extension("e-d2", "202", "Bob", ""), extension("e-d3", "203", "Carol", "vm-carol"),
		extension("e-d4", "204", "Dave", "vm-carol"),
		{ID: "vm-carol", TenantID: "t-acme", Kind: pbxapi.KindVoicemail, Name: "Carol's", Voicemail: &pbxapi.Voicemail{Email: "carol@example.com", Attach: true}},
	}
}

// calls is the service's side for tests: the office's engine, and how
// each call ended.
type calls struct {
	ends     chan string
	mail     chan *email.Message // the e-mail sent
	media    chan string         // the legs' audio quality, kept once a bridge is over
	trunkICE bool                // the provider's trunk runs ICE
}

func (thisRef *calls) Engine(_ context.Context, call *engine.Call, _ string) (*engine.Engine, error) {
	objects := office()
	for i := range objects {
		if objects[i].Trunk != nil {
			trunk := *objects[i].Trunk
			trunk.ICE = thisRef.trunkICE
			objects[i].Trunk = &trunk
		}
	}
	g := model.NewGraph(objects)
	if call.Extension != nil {
		extension := g.ByID[call.Extension.ID]
		call.Extension, call.From = &extension, extension.Number
	}
	return &engine.Engine{Graph: g, Clock: wallClock{}, Observer: &observer{ends: thisRef.ends, media: thisRef.media}}, nil
}

func (thisRef *calls) Mailbox(_ context.Context, _, extensionID string) (pbxapi.Object, error) {
	g := model.NewGraph(office())
	if box, ok := g.ByID[g.ByID[extensionID].Extension.VoicemailID]; ok {
		return box, nil
	}
	return pbxapi.Object{}, pbxapi.ErrNotFound
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

type observer struct {
	ends  chan string
	media chan string
	steps []string
}

func (thisRef *observer) Step(_ pbxapi.Object, kind, detail string) {
	if kind == "media" { // after End, from the bridge
		select {
		case thisRef.media <- detail:
		default:
		}
		return
	}
	thisRef.steps = append(thisRef.steps, detail)
}
func (thisRef *observer) End(how, detail string) {
	thisRef.ends <- how + ": " + detail + " [" + strings.Join(thisRef.steps, "; ") + "]"
}
func (*observer) Answered(*pbxapi.Object) {}
func (*observer) Hangup()                 {}

func newCallWorld(t *testing.T) (*world, *calls) {
	c := &calls{ends: make(chan string, 8), mail: make(chan *email.Message, 4), media: make(chan string, 16)}
	m := media.New(media.Settings{Address: netip.MustParseAddr("127.0.0.1"), First: 33000, Last: 33999,
		ICEAddresses: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}) // ICE gathers on loopback, its candidates carrying pbxd's address
	w := newWorldWith(t, func(s *Settings) {
		s.Calls, s.Media, s.Voicemail = c, m, t.TempDir()
		s.MailFrom = email.Address{Name: "PBX", Address: "pbx@example.com"}
		s.Mail = func(_ context.Context, message *email.Message) error {
			c.mail <- message
			return nil
		}
	})
	return w, c
}

func (thisRef *calls) end(t *testing.T) string {
	t.Helper()
	select {
	case end := <-thisRef.ends:
		return end
	case <-time.After(10 * time.Second):
		t.Fatal("the call did not end")
		return ""
	}
}

func registered(t *testing.T, w *world, address, user string) *siptest.Phone {
	t.Helper()
	phone := w.phone(address, user, secret, "udp", nil)
	if status := w.register(phone, time.Hour); status != 200 {
		t.Fatalf("%s registering: %d", user, status)
	}
	return phone
}

func incoming(t *testing.T, phone *siptest.Phone) *dialog.Dialog {
	t.Helper()
	select {
	case call := <-phone.Incoming():
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("the phone did not ring")
		return nil
	}
}

func TestCallAnswered(t *testing.T) {
	w, c := newCallWorld(t)
	alice := registered(t, w, "192.0.2.10", "alice201")
	bob := registered(t, w, "192.0.2.11", "bob202")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	invitation, err := alice.Call(ctx, "sip:202@acme.pbx.example.com")
	if err != nil {
		t.Fatal(err)
	}
	ringing := incoming(t, bob)
	if from, _ := ringing.Invite().Request().Header.From(); from.URI.User != "201" || from.Display != "Alice" {
		t.Fatalf("bob sees the call from %+v", from)
	}
	if err := ringing.Ring(180, "", nil); err != nil {
		t.Fatal(err)
	}
	// alice hears it ring: pbxd's 180
	select {
	case progress := <-invitation.Progress():
		for progress.Response == nil || progress.Response.StatusCode < 180 {
			progress = <-invitation.Progress()
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no 180 for alice")
	}
	if err := bob.Accept(ringing); err != nil {
		t.Fatal(err)
	}
	call, response, err := invitation.Wait(ctx)
	if err != nil {
		t.Fatalf("alice's call: %v, %v", response, err)
	}
	if !strings.Contains(string(response.Body), "c=IN IP4 192.0.2.1") || !strings.Contains(string(response.Body), "PCMU/8000") {
		t.Fatalf("pbxd's answer to alice:\n%s", response.Body)
	}
	// alice holds: pbxd answers the re-INVITE itself
	if response, err := alice.Hold(ctx, call); err != nil || response.StatusCode != 200 || siptest.Direction(response.Body) != "recvonly" {
		t.Fatalf("hold: %v, %v", response, err)
	}
	if response, err := alice.Resume(ctx, call); err != nil || response.StatusCode != 200 {
		t.Fatalf("resume: %v, %v", response, err)
	}
	// alice hangs up: bob's call ends with pbxd's BYE
	if err := call.End(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ringing.Done():
		if !errors.Is(ringing.Err(), dialog.ErrByeReceived) {
			t.Fatalf("bob's call ended: %v", ringing.Err())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bob's call goes on")
	}
	if end := c.end(t); !strings.HasPrefix(end, "answered: 202 \"Bob\" answers") {
		t.Fatalf("the call: %s", end)
	}
	// once the bridge is over, each leg's audio quality (R19's
	// Session.Stats) is kept: siptest's phones send no audio
	for _, who := range []string{"201 PCMU: no audio received", "202 PCMU: no audio received"} {
		select {
		case quality := <-c.media:
			if !strings.HasPrefix(quality, who) {
				t.Fatalf("a leg's quality %q, want %q…", quality, who)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no quality kept for %s", who)
		}
	}
}

func TestCallNotAnswered(t *testing.T) {
	w, c := newCallWorld(t)
	alice := registered(t, w, "192.0.2.10", "alice201")
	bob := registered(t, w, "192.0.2.11", "bob202")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	status := func(to string) int {
		invitation, err := alice.Call(ctx, "sip:"+to+"@acme.pbx.example.com")
		if err != nil {
			t.Fatal(err)
		}
		_, response, _ := invitation.Wait(ctx)
		if response == nil {
			return 0
		}
		return response.StatusCode
	}

	// bob lets it ring past its 2 s
	go func() { incoming(t, bob).Ring(180, "", nil) }()
	if s := status("202"); s != 480 {
		t.Fatalf("unanswered: %d", s)
	}
	if end := c.end(t); !strings.Contains(end, "no answer") {
		t.Fatalf("unanswered: %s", end)
	}
	// bob busy
	go func() { incoming(t, bob).Reject(486, "") }()
	if s := status("202"); s != 486 {
		t.Fatalf("busy: %d", s)
	}
	if end := c.end(t); !strings.Contains(end, "202 is busy") {
		t.Fatalf("busy: %s", end)
	}
	// a number nobody has
	if s := status("299"); s != 404 {
		t.Fatalf("a number nobody has: %d", s)
	}
	c.end(t)

	// alice gives up while bob's phone rings: bob's stops
	invitation, err := alice.Call(ctx, "sip:202@acme.pbx.example.com")
	if err != nil {
		t.Fatal(err)
	}
	ringing := incoming(t, bob)
	ringing.Ring(180, "", nil)
	invitation.Cancel()
	select {
	case <-ringing.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("bob's phone rings on after alice gave up")
	}
	if end := c.end(t); !strings.Contains(end, "hung up") {
		t.Fatalf("given up: %s", end)
	}
}

// TestPhonesHuntedByQ: an extension's phones ring by their bindings' q
// (dialog's Fork.Hunt, R19): alice's desk phone (q=1.0) first and alone,
// her second phone (q=0.5) once the first has declined, and it answers.
func TestPhonesHuntedByQ(t *testing.T) {
	w, c := newCallWorld(t)
	phoneWithQ := func(address, q string) *siptest.Phone {
		phone, err := siptest.NewPhone(w.network, address, siptest.PhoneSettings{
			AOR: "sip:alice201@acme.pbx.example.com", Password: secret, Q: q,
			Listen: []string{"udp://:5060"}, Proxy: "udp://" + pbxAddress + ":5060",
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { phone.Stack.Close() })
		if status := w.register(phone, time.Hour); status != 200 {
			t.Fatalf("registering at q=%s: %d", q, status)
		}
		return phone
	}
	desk := phoneWithQ("192.0.2.10", "1.0")
	second := phoneWithQ("192.0.2.20", "0.5")
	bob := registered(t, w, "192.0.2.11", "bob202")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	invitation, err := bob.Call(ctx, "sip:201@acme.pbx.example.com")
	if err != nil {
		t.Fatal(err)
	}
	ringing := incoming(t, desk)
	select {
	case <-second.Incoming():
		t.Fatal("the q=0.5 phone rings with the q=1.0 one")
	case <-time.After(300 * time.Millisecond):
	}
	if err := ringing.Reject(480, ""); err != nil {
		t.Fatal(err)
	}
	answering := incoming(t, second)
	if err := second.Accept(answering); err != nil {
		t.Fatal(err)
	}
	call, response, err := invitation.Wait(ctx)
	if err != nil {
		t.Fatalf("bob's call: %v, %v", response, err)
	}
	if err := call.End(ctx); err != nil {
		t.Fatal(err)
	}
	if end := c.end(t); !strings.HasPrefix(end, "answered: 201 \"Alice\" answers") {
		t.Fatalf("the call: %s", end)
	}
}

func TestVoicemail(t *testing.T) {
	w, c := newCallWorld(t)
	alice := registered(t, w, "192.0.2.10", "alice201")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// carol has no phone: her voicemail answers
	invitation, err := alice.Call(ctx, "sip:203@acme.pbx.example.com")
	if err != nil {
		t.Fatal(err)
	}
	call, response, err := invitation.Wait(ctx)
	if err != nil {
		t.Fatalf("voicemail: %v, %v", response, err)
	}
	time.Sleep(2500 * time.Millisecond) // the beep, then a message
	call.End(ctx)
	if end := c.end(t); !strings.HasPrefix(end, "voicemail:") {
		t.Fatalf("the call: %s", end)
	}
	messages, _ := filepath.Glob(filepath.Join(w.server.settings.Voicemail, "t-acme", "vm-carol", "*-201.wav"))
	if len(messages) != 1 {
		t.Fatalf("carol's messages: %v", messages)
	}
	if info, err := os.Stat(messages[0]); err != nil || info.Size() < 44 {
		t.Fatalf("the message's file: %v, %v", info, err)
	}
}

// answered is a call from caller to number, answered by callee: the
// caller's dialog and the callee's.
func answered(t *testing.T, ctx context.Context, caller, callee *siptest.Phone, number string) (*dialog.Dialog, *dialog.Dialog) {
	t.Helper()
	invitation, err := caller.Call(ctx, "sip:"+number+"@acme.pbx.example.com")
	if err != nil {
		t.Fatal(err)
	}
	ringing := incoming(t, callee)
	if err := callee.Accept(ringing); err != nil {
		t.Fatal(err)
	}
	call, response, err := invitation.Wait(ctx)
	if err != nil {
		t.Fatalf("calling %s: %v, %v", number, response, err)
	}
	return call, ringing
}

func ended(t *testing.T, d *dialog.Dialog, who string) {
	t.Helper()
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("%s's call goes on", who)
	}
}

func goesOn(t *testing.T, d *dialog.Dialog, who string) {
	t.Helper()
	select {
	case <-d.Done():
		t.Fatalf("%s's call ended: %v", who, d.Err())
	case <-time.After(300 * time.Millisecond):
	}
}

func TestHold(t *testing.T) {
	w, c := newCallWorld(t)
	alice := registered(t, w, "192.0.2.10", "alice201")
	bob := registered(t, w, "192.0.2.11", "bob202")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	call, _ := answered(t, ctx, alice, bob, "202")
	held := func() (n int) {
		w.server.legs.Range(func(key, _ any) bool {
			if key.(*leg).media.Held() {
				n++
			}
			return true
		})
		return n
	}
	// bob's leg: what pbxd sends bob (the phones send no audio, so only
	// the music on hold)
	var bobLeg *leg
	w.server.legs.Range(func(key, _ any) bool {
		if l := key.(*leg); l.number == "202" {
			bobLeg = l
		}
		return true
	})
	sent := func() uint64 { return bobLeg.media.Stats().Sent.Packets }
	if response, err := alice.Hold(ctx, call); err != nil || response.StatusCode != 200 {
		t.Fatalf("hold: %v, %v", response, err)
	}
	if held() != 1 {
		t.Fatal("alice's leg not held: bob would hear her, not the music")
	}
	time.Sleep(500 * time.Millisecond)
	if n := sent(); n < 15 {
		t.Fatalf("bob was sent %d packets of music in 0.5 s", n)
	}
	alice.Resume(ctx, call)
	if held() != 0 {
		t.Fatal("still held after resuming")
	}
	time.Sleep(100 * time.Millisecond)
	before := sent()
	time.Sleep(300 * time.Millisecond)
	if after := sent(); after != before {
		t.Fatalf("the music goes on after resuming: %d packets more", after-before)
	}
	call.End(ctx)
	c.end(t)
}

func TestBlindTransfer(t *testing.T) {
	w, c := newCallWorld(t)
	alice := registered(t, w, "192.0.2.10", "alice201")
	bob := registered(t, w, "192.0.2.11", "bob202")
	dave := registered(t, w, "192.0.2.14", "dave204")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	aliceCall, bobCall := answered(t, ctx, alice, bob, "202")

	// bob sends alice on to dave
	if _, err := bob.Transfer(ctx, bobCall, "sip:204@acme.pbx.example.com"); err != nil {
		t.Fatalf("bob's REFER: %v", err)
	}
	ended(t, bobCall, "bob")
	ringing := incoming(t, dave)
	if from, _ := ringing.Invite().Request().Header.From(); from.URI.User != "201" {
		t.Fatalf("dave sees the call from %+v, not alice", from)
	}
	if err := dave.Accept(ringing); err != nil {
		t.Fatal(err)
	}
	goesOn(t, aliceCall, "alice")
	// dave hangs up: alice's call ends
	ringing.End(ctx)
	ended(t, aliceCall, "alice")
	ends := []string{c.end(t), c.end(t)}
	if !strings.Contains(strings.Join(ends, "\n"), "204 \"Dave\" answers") {
		t.Fatalf("the calls: %q", ends)
	}
}

func TestAttendedTransfer(t *testing.T) {
	w, c := newCallWorld(t)
	alice := registered(t, w, "192.0.2.10", "alice201")
	bob := registered(t, w, "192.0.2.11", "bob202")
	dave := registered(t, w, "192.0.2.14", "dave204")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	aliceCall, bobCall := answered(t, ctx, alice, bob, "202")
	// bob holds alice and asks dave first
	if response, err := bob.Hold(ctx, bobCall); err != nil || response.StatusCode != 200 {
		t.Fatalf("bob holds: %v, %v", response, err)
	}
	consultation, daveCall := answered(t, ctx, bob, dave, "204")
	if _, err := bob.AttendedTransfer(ctx, bobCall, consultation); err != nil {
		t.Fatalf("bob's REFER with Replaces: %v", err)
	}
	ended(t, bobCall, "bob's first")
	ended(t, consultation, "bob's second")
	goesOn(t, aliceCall, "alice")
	goesOn(t, daveCall, "dave")
	// alice and dave talk; alice hangs up and dave's call ends
	aliceCall.End(ctx)
	ended(t, daveCall, "dave")
	c.end(t)
	c.end(t)
}

// provider is acme's IP trunk at 198.51.100.1, which writes numbers
// without "+".
func provider() pbxapi.Object {
	return pbxapi.Object{ID: "trunk-1", TenantID: "t-acme", Kind: pbxapi.KindTrunk, Name: "Provider",
		Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkIP, Host: "198.51.100.1", NumberFormat: pbxapi.NumberE164NoPlus}}
}

func providerPhone(t *testing.T, w *world) *siptest.Phone {
	t.Helper()
	phone, err := siptest.NewPhone(w.network, "198.51.100.1", siptest.PhoneSettings{AOR: "sip:15551234567@198.51.100.1", Proxy: "udp://" + pbxAddress + ":5060"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { phone.Stack.Close() })
	return phone
}

func waitTrunks(t *testing.T, s *Server, tenantID string, want string) []pbxapi.TrunkStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		states := s.TrunkStates(tenantID)
		if len(states) > 0 && states[0].State == want {
			return states
		}
		if time.Now().After(deadline) {
			t.Fatalf("the trunks: %+v, want %s", states, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestTrunkCalls(t *testing.T) {
	w, c := newCallWorld(t)
	bob := registered(t, w, "192.0.2.11", "bob202")
	alice := registered(t, w, "192.0.2.10", "alice201")
	provider := providerPhone(t, w)
	if states := waitTrunks(t, w.server, "t-acme", pbxapi.TrunkReady); states[0].Addresses[0] != "198.51.100.1" {
		t.Fatalf("the IP trunk: %+v", states)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// a call in to the DID, as the provider writes it: to bob
	invitation, err := provider.Call(ctx, "sip:12125550100@"+pbxAddress)
	if err != nil {
		t.Fatal(err)
	}
	ringing := incoming(t, bob)
	if from, _ := ringing.Invite().Request().Header.From(); from.URI.User != "+15551234567" {
		t.Fatalf("bob sees the call from %+v", from)
	}
	bob.Accept(ringing)
	call, response, err := invitation.Wait(ctx)
	if err != nil {
		t.Fatalf("the call in: %v, %v", response, err)
	}
	call.End(ctx)
	if end := c.end(t); !strings.Contains(end, "202 \"Bob\" answers") || !strings.Contains(end, "+12125550100") {
		t.Fatalf("the call in: %s", end)
	}

	// a number nobody routes is refused
	invitation, err = provider.Call(ctx, "sip:12125550999@"+pbxAddress)
	if err != nil {
		t.Fatal(err)
	}
	if _, response, _ := invitation.Wait(ctx); response == nil || response.StatusCode != 404 {
		t.Fatalf("a DID not the tenant's: %v", response)
	}
	c.end(t)

	// alice dials out with 9: through the trunk, in its form, her caller ID
	invitation, err = alice.Call(ctx, "sip:92125550199@acme.pbx.example.com")
	if err != nil {
		t.Fatal(err)
	}
	out := incoming(t, provider)
	request := out.Invite().Request()
	from, _ := request.Header.From()
	if request.URI.User != "12125550199" || request.URI.Host != "198.51.100.1" || from.URI.User != "12125550101" || from.Display != "Alice" {
		t.Fatalf("the provider got %s from %+v", request.URI.String(), from)
	}
	provider.Accept(out)
	if _, response, err := invitation.Wait(ctx); err != nil {
		t.Fatalf("the call out: %v, %v", response, err)
	}
	out.End(ctx)
	if end := c.end(t); !strings.Contains(end, "out through trunk \"Provider\" as 12125550199") {
		t.Fatalf("the call out: %s", end)
	}
}

// TestTrunkCallsWithICE: a call out through a trunk that runs ICE is
// offered with a full agent's credentials and candidates (carrying pbxd's
// address), and a far end that answers without ICE still takes the call
// (the leg falls back to plain RTP), R19.
func TestTrunkCallsWithICE(t *testing.T) {
	w, c := newCallWorld(t)
	c.trunkICE = true
	alice := registered(t, w, "192.0.2.10", "alice201")
	provider := providerPhone(t, w)
	waitTrunks(t, w.server, "t-acme", pbxapi.TrunkReady)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	invitation, err := alice.Call(ctx, "sip:92125550199@acme.pbx.example.com")
	if err != nil {
		t.Fatal(err)
	}
	out := incoming(t, provider)
	offer := string(out.Invite().Request().Body)
	for _, want := range []string{"a=ice-ufrag:", "a=ice-pwd:", "a=candidate:", " 192.0.2.1 ", "typ host", "c=IN IP4 192.0.2.1"} {
		if !strings.Contains(offer, want) {
			t.Fatalf("the trunk's offer lacks %q:\n%s", want, offer)
		}
	}
	provider.Accept(out) // siptest's answer has no ICE
	if _, response, err := invitation.Wait(ctx); err != nil {
		t.Fatalf("the call out: %v, %v", response, err)
	}
	out.End(ctx)
	if end := c.end(t); !strings.Contains(end, "out through trunk \"Provider\"") {
		t.Fatalf("the call out: %s", end)
	}
}

func TestTrunkRegistration(t *testing.T) {
	// the provider is another pbxd: acme's, every domain its own
	w := newWorldWith(t, func(s *Settings) { s.Domains.Default = "acme" })
	directory := registrar.NewDirectory()
	directory.Load("t-two", "two", []pbxapi.Object{{ID: "up", TenantID: "t-two", Kind: pbxapi.KindTrunk, Name: "Up",
		Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkRegister, Host: pbxAddress, Username: "alice201", Secret: secret}}})
	two, err := Start(Settings{Listen: []string{"udp://:5060"}, Directory: directory, Location: registrar.NewLocation(),
		Qualify: -1, Network: w.network.Host("192.0.2.2")})
	if err != nil {
		t.Fatal(err)
	}
	states := waitTrunks(t, two, "t-two", pbxapi.TrunkRegistered)
	if states[0].Expires.Before(time.Now().Add(30 * time.Minute)) {
		t.Fatalf("registered until %v", states[0].Expires)
	}
	if bindings := w.location.Device("d1"); len(bindings) != 1 || bindings[0].Source.Addr() != netip.MustParseAddr("192.0.2.2") {
		t.Fatalf("the provider's bindings: %+v", bindings)
	}
	// the trunk removed: it unregisters
	directory.Load("t-two", "two", nil)
	deadline := time.Now().Add(5 * time.Second)
	for len(w.location.Device("d1")) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the trunk removed stays registered")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := two.Close(); err != nil {
		t.Fatal(err)
	}

	// a wrong secret: failed, with the provider's answer
	directory = registrar.NewDirectory()
	directory.Load("t-two", "two", []pbxapi.Object{{ID: "up", TenantID: "t-two", Kind: pbxapi.KindTrunk, Name: "Up",
		Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkRegister, Host: pbxAddress, Username: "alice201", Secret: "not the secret at all"}}})
	two, err = Start(Settings{Listen: []string{"udp://:5060"}, Directory: directory, Location: registrar.NewLocation(),
		Qualify: -1, Network: w.network.Host("192.0.2.3")})
	if err != nil {
		t.Fatal(err)
	}
	defer two.Close()
	if states := waitTrunks(t, two, "t-two", pbxapi.TrunkFailed); !strings.Contains(states[0].Detail, "401") && !strings.Contains(states[0].Detail, "refused") {
		t.Fatalf("a wrong secret: %+v", states)
	}
}

// leaveMessage calls carol's voicemail from phone and speaks for 2 s.
func leaveMessage(t *testing.T, ctx context.Context, phone *siptest.Phone) {
	t.Helper()
	invitation, err := phone.Call(ctx, "sip:203@acme.pbx.example.com")
	if err != nil {
		t.Fatal(err)
	}
	call, response, err := invitation.Wait(ctx)
	if err != nil {
		t.Fatalf("voicemail: %v, %v", response, err)
	}
	time.Sleep(2500 * time.Millisecond)
	call.End(ctx)
}

func TestMessageWaiting(t *testing.T) {
	w, c := newCallWorld(t)
	alice := registered(t, w, "192.0.2.10", "alice201")
	dave := registered(t, w, "192.0.2.14", "dave204")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// dave's phone watches his box (carol's, in this office)
	request := sip.NewRequest(sip.SUBSCRIBE, sip.MustParseURI("sip:204@acme.pbx.example.com"))
	request.Header.Add("From", "<sip:dave204@acme.pbx.example.com>")
	request.Header.Add("To", "<sip:204@acme.pbx.example.com>")
	request.Header.Add("Event", "message-summary")
	request.Header.Add("Accept", "application/simple-message-summary")
	settings := dialog.SubscribeSettings{Settings: dave.DialogSettings(), Expires: time.Hour}
	settings.Options = []sip.Option{sip.Next("udp://" + pbxAddress + ":5060")}
	subscription, response, err := dialog.Subscribe(ctx, dave.Stack, request, settings)
	if err != nil {
		t.Fatalf("subscribing: %v, %v", response, err)
	}
	waiting := func() *dialog.MessageSummary {
		t.Helper()
		select {
		case n := <-subscription.Notifications():
			summary, err := dialog.ParseMessageSummary(n.Request.Body)
			if err != nil {
				t.Fatal(err)
			}
			return summary
		case <-time.After(10 * time.Second):
			t.Fatal("no NOTIFY")
			return nil
		}
	}
	if summary := waiting(); summary.Waiting {
		t.Fatalf("an empty box: %+v", summary)
	}

	// alice leaves a message: the light comes on, the e-mail goes
	leaveMessage(t, ctx, alice)
	c.end(t)
	if summary := waiting(); !summary.Waiting || summary.Classes[0].New != 1 {
		t.Fatalf("after a message: %+v", summary)
	}
	select {
	case message := <-c.mail:
		if message.To[0].Address != "carol@example.com" || !strings.HasPrefix(message.Subject, "Voicemail from 201 (0:0") ||
			len(message.Attachments) != 1 || message.Attachments[0].Type != "audio/wav" {
			t.Fatalf("the e-mail: %+v", message)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no e-mail")
	}

	// dave listens (*97): the message, then 7 deletes it
	invitation, err := dave.Call(ctx, "sip:*97@acme.pbx.example.com")
	if err != nil {
		t.Fatal(err)
	}
	call, response, err := invitation.Wait(ctx)
	if err != nil {
		t.Fatalf("*97: %v, %v", response, err)
	}
	// siptest's phones send no digits: the message is kept as heard
	select {
	case <-call.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("*97 did not end")
	}
	if summary := waiting(); summary.Waiting || summary.Classes[0].Old != 1 {
		t.Fatalf("after listening: %+v", summary)
	}
}
