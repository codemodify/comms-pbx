package media

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestICE: a leg offered with ICE (a full agent, controlling) and one
// answering it with ICE (a full agent, controlled), over loopback: both
// descriptions carry credentials and candidates, the agents select a pair,
// and a second of tone crosses it (R19).
func TestICE(t *testing.T) {
	m := New(Settings{First: 36000, Last: 36999})
	defer m.Close()
	caller, offer, err := m.OfferICE(loopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer caller.Close()
	for _, want := range []string{"a=ice-ufrag:", "a=ice-pwd:", "a=candidate:", "typ host"} {
		if !strings.Contains(string(offer), want) {
			t.Fatalf("the offer lacks %q:\n%s", want, offer)
		}
	}
	callee, answer, err := m.AnswerICE(offer, loopback)
	if err != nil {
		t.Fatal(err)
	}
	defer callee.Close()
	if callee.agent == nil || !strings.Contains(string(answer), "a=candidate:") {
		t.Fatalf("answered without ICE:\n%s", answer)
	}
	if err := caller.Answered(answer); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, leg := range []*Leg{caller, callee} {
		if _, err := leg.agent.Connect(ctx); err != nil {
			t.Fatalf("ICE: %v", err)
		}
	}
	heard(t, ctx, caller, callee)
}

// TestICEFallsBack: a far end that answers an ICE offer without ICE (a
// plain leg here, as a phone without ICE does) is sent plain RTP on the
// agent's default candidates, the sockets the offer named (none bound
// again); an offer without ICE is answered without it.
func TestICEFallsBack(t *testing.T) {
	m := New(Settings{First: 37000, Last: 37999})
	defer m.Close()
	caller, offer, err := m.OfferICE(loopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer caller.Close()
	port := caller.port()
	callee, answer, err := m.Answer(offer, loopback) // knows nothing of ICE
	if err != nil {
		t.Fatal(err)
	}
	defer callee.Close()
	if strings.Contains(string(answer), "a=ice-ufrag") {
		t.Fatalf("a plain leg answered with ICE:\n%s", answer)
	}
	if err := caller.Answered(answer); err != nil {
		t.Fatal(err)
	}
	selected, ok := caller.agent.Selected(1)
	if !ok || caller.port() != port || int(selected.Local.Address.Port()) != port ||
		selected.Remote.Address.Port() != callee.session.LocalAddr().Port() {
		t.Fatalf("after an answer without ICE: port %d (offered %d), %+v", caller.port(), port, selected)
	}
	if rtcp, ok := caller.agent.Selected(2); !ok || int(rtcp.Local.Address.Port()) != port+1 {
		t.Fatalf("RTCP %+v", rtcp)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	heard(t, ctx, caller, callee)

	// an offer without ICE: AnswerICE answers without it
	plain, plainOffer, err := m.Offer(loopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	answering, plainAnswer, err := m.AnswerICE(plainOffer, loopback)
	if err != nil {
		t.Fatal(err)
	}
	defer answering.Close()
	if answering.agent != nil || strings.Contains(string(plainAnswer), "a=ice-ufrag") {
		t.Fatalf("an offer without ICE answered with it:\n%s", plainAnswer)
	}
}

// heard has from play a second of tone and to record it.
func heard(t *testing.T, ctx context.Context, from, to *Leg) {
	t.Helper()
	recording := filepath.Join(t.TempDir(), "heard.wav")
	done := make(chan error, 1)
	go func() {
		_, err := to.Record(ctx, recording, 1500*time.Millisecond)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if _, err := from.PlaySamples(ctx, tone(), false); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := loud(t, recording); n < Rate/4 {
		t.Fatalf("%d loud samples heard: the tone did not cross", n)
	}
}
