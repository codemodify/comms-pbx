package sipserver

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/internal/media"
	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/pbxapi"
	"goframework.io/networking-sip/dialog"
	"goframework.io/networking-sip/siptest"
)

// office is acme's extensions: 201 alice (device d1), 202 bob (d2), 203
// carol with voicemail and no phone; each rings 2 s.
func office() []pbxapi.Object {
	extension := func(id, number, name, voicemail string) pbxapi.Object {
		return pbxapi.Object{ID: id, TenantID: "t-acme", Kind: pbxapi.KindExtension, Number: number, Name: name,
			Extension: &pbxapi.Extension{RingSeconds: 2, VoicemailID: voicemail}}
	}
	return []pbxapi.Object{
		extension("e-d1", "201", "Alice", ""), extension("e-d2", "202", "Bob", ""), extension("e-d3", "203", "Carol", "vm-carol"),
		extension("e-d4", "204", "Dave", ""),
		{ID: "vm-carol", TenantID: "t-acme", Kind: pbxapi.KindVoicemail, Name: "Carol's", Voicemail: &pbxapi.Voicemail{}},
	}
}

// calls is the service's side for tests: the office's engine, and how
// each call ended.
type calls struct {
	mutex sync.Mutex
	ends  chan string
}

func (thisRef *calls) Engine(_ context.Context, call *engine.Call, _ string) (*engine.Engine, error) {
	g := model.NewGraph(office())
	extension := g.ByID[call.Extension.ID]
	call.Extension, call.From = &extension, extension.Number
	return &engine.Engine{Graph: g, Clock: wallClock{}, Observer: &observer{ends: thisRef.ends}}, nil
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

type observer struct {
	ends  chan string
	steps []string
}

func (thisRef *observer) Step(_ pbxapi.Object, kind, detail string) {
	thisRef.steps = append(thisRef.steps, detail)
}
func (thisRef *observer) End(how, detail string) {
	thisRef.ends <- how + ": " + detail + " [" + strings.Join(thisRef.steps, "; ") + "]"
}
func (*observer) Answered(*pbxapi.Object) {}
func (*observer) Hangup()                 {}

func newCallWorld(t *testing.T) (*world, *calls) {
	c := &calls{ends: make(chan string, 8)}
	m := media.New(media.Settings{Address: netip.MustParseAddr("127.0.0.1"), First: 33000, Last: 33999})
	w := newWorldWith(t, func(s *Settings) {
		s.Calls, s.Media, s.Voicemail = c, m, t.TempDir()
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
	time.Sleep(1500 * time.Millisecond) // the beep, then a message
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
