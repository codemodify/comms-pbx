package media

import (
	"context"
	"encoding/binary"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
	spec "goframework.io/codecs-audio-spec"
	wav "goframework.io/codecs-container-wav"
	rtp "goframework.io/networking-rtp"
	sdp "goframework.io/networking-sdp"
)

var loopback = netip.MustParseAddr("127.0.0.1")

// call is a phone's leg and pbxd's leg answering it, over loopback.
func call(t *testing.T, m *Media) (phone, pbx *Leg) {
	t.Helper()
	phone, offer, err := m.Offer(loopback, nil)
	if err != nil {
		t.Fatal(err)
	}
	pbx, answer, err := m.Answer(offer, loopback)
	if err != nil {
		t.Fatal(err)
	}
	if err := phone.Answered(answer); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { phone.Close(); pbx.Close() })
	return phone, pbx
}

// tone is a second of 440 Hz at half scale.
func tone() []int16 {
	samples := make([]int16, Rate)
	for i := range samples {
		samples[i] = int16(16000 * math.Sin(2*math.Pi*440*float64(i)/Rate))
	}
	return samples
}

func loud(t *testing.T, path string) int {
	t.Helper()
	samples, err := readWAV(path)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range samples {
		if s > 8000 || s < -8000 {
			n++
		}
	}
	return n
}

func TestBridge(t *testing.T) {
	m := New(Settings{First: 31000, Last: 31999})
	defer m.Close()
	alice, aliceLeg := call(t, m)
	bob, bobLeg := call(t, m)
	if aliceLeg.Codec() != "PCMU" || bob.Codec() != "PCMU" {
		t.Fatalf("codecs %q, %q", aliceLeg.Codec(), bob.Codec())
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Bridge(ctx, aliceLeg, bobLeg)
	time.Sleep(50 * time.Millisecond)

	// alice speaks; bob hears it, relayed without decoding
	recording := filepath.Join(t.TempDir(), "bob.wav")
	heard := make(chan time.Duration)
	go func() {
		length, err := bob.Record(ctx, recording, 1500*time.Millisecond)
		if err != nil {
			t.Error(err)
		}
		heard <- length
	}()
	if _, err := alice.PlaySamples(ctx, tone(), false); err != nil {
		t.Fatal(err)
	}
	if length := <-heard; length < 800*time.Millisecond {
		t.Fatalf("bob heard %v of alice's second", length)
	}
	if n := loud(t, recording); n < Rate/4 {
		t.Fatalf("bob's recording has %d loud samples: the tone did not come through", n)
	}
	// alice's digits reach bob too
	if err := alice.SendDigits(ctx, "5"); err != nil {
		t.Fatal(err)
	}
	if digits, _ := bob.Collect(ctx, 1, time.Second); digits != "5" {
		t.Fatalf("bob got digits %q", digits)
	}
	if stats := aliceLeg.Stats(); stats.Received.Packets < 40 {
		t.Fatalf("alice's leg received %+v", stats.Received)
	}
	// what a call's record keeps of it (R19's Session.Stats)
	if quality := aliceLeg.Quality(); !strings.HasPrefix(quality, "PCMU: ") || !strings.Contains(quality, " packets received, 0 lost (0.0%), jitter ") {
		t.Fatalf("alice's leg's quality: %q", quality)
	}
}

// TestQuality: a leg's RTP figures in words, for a call's record.
func TestQuality(t *testing.T) {
	for _, c := range []struct {
		codec string
		stats rtp.Stats
		want  string
	}{
		{"PCMU", rtp.Stats{}, "PCMU: no audio received; 0 sent"},
		{"", rtp.Stats{Sent: rtp.Counts{Packets: 7}}, "no codec: no audio received; 7 sent"},
		{"PCMA", rtp.Stats{
			Received:  rtp.Reception{Packets: 990, Expected: 1000, Lost: 10, Jitter: 4200 * time.Microsecond},
			Sent:      rtp.Counts{Packets: 1000},
			Remote:    rtp.RemoteReport{Time: time.Now(), Lost: 3, Jitter: 2500 * time.Microsecond},
			RoundTrip: 23400 * time.Microsecond,
		}, "PCMA: 990 packets received, 10 lost (1.0%), jitter 4.2 ms; 1000 sent, the far end lost 3, jitter 2.5 ms; round trip 23.4 ms"},
		{"PCMU", rtp.Stats{Received: rtp.Reception{Packets: 5, Expected: 4, Lost: -1}}, "PCMU: 5 packets received, 0 lost (0.0%), jitter 0.0 ms; 0 sent"},
	} {
		if got := Quality(c.codec, c.stats); got != c.want {
			t.Errorf("Quality = %q\nwant      %q", got, c.want)
		}
	}
}

func TestDigitsAndPrompts(t *testing.T) {
	m := New(Settings{First: 32000, Last: 32999, Prompts: t.TempDir()})
	defer m.Close()
	caller, leg := call(t, m)
	ctx := context.Background()

	// the menu's digits, "#" ending them
	go caller.SendDigits(ctx, "12#9")
	if digits, err := leg.Collect(ctx, 4, 2*time.Second); err != nil || digits != "12" {
		t.Fatalf("collected %q, %v", digits, err)
	}
	if digits, _ := leg.Collect(ctx, 4, 500*time.Millisecond); digits != "9" {
		t.Fatalf("typed ahead: %q", digits)
	}

	// a prompt of a 16 kHz WAV, resampled, interrupted by a digit
	writeWAV(t, filepath.Join(m.settings.Prompts, "welcome.wav"), 16000, 3*16000)
	prompt := pbxapi.Object{Name: "Welcome", Kind: pbxapi.KindPrompt, Prompt: &pbxapi.Prompt{File: "welcome.wav"}}
	go func() {
		time.Sleep(300 * time.Millisecond)
		caller.SendDigits(ctx, "3")
	}()
	started := time.Now()
	digit, err := leg.Play(ctx, prompt, true)
	if err != nil || digit != "3" || time.Since(started) > 2*time.Second {
		t.Fatalf("an interrupted prompt: %q, %v after %v", digit, err, time.Since(started))
	}
	// played whole, the caller hears it
	recording := filepath.Join(t.TempDir(), "heard.wav")
	done := make(chan struct{})
	go func() {
		caller.Record(ctx, recording, 3500*time.Millisecond)
		close(done)
	}()
	if digit, err := leg.Play(ctx, prompt, false); err != nil || digit != "" {
		t.Fatalf("the prompt whole: %q, %v", digit, err)
	}
	<-done
	if n := loud(t, recording); n < Rate {
		t.Fatalf("the caller heard %d loud samples of a 3 s prompt", n)
	}
	if _, err := leg.Play(ctx, pbxapi.Object{Name: "gone", Prompt: &pbxapi.Prompt{File: "gone.wav"}}, false); err == nil {
		t.Fatal("a prompt whose file is missing played")
	}
}

func writeWAV(t *testing.T, path string, rate, n int) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	writer, err := wav.Create(file, wav.Settings{Format: spec.Format{Rate: rate, Channels: 1, Sample: spec.S16}})
	if err != nil {
		t.Fatal(err)
	}
	frame := spec.Frame{Format: spec.Format{Rate: rate, Channels: 1, Sample: spec.S16}, Samples: n, S16: make([]int16, n)}
	for i := range frame.S16 {
		frame.S16[i] = int16(16000 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
	}
	if err := writer.WriteFrame(&frame); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTone(t *testing.T) {
	beep, err := Tone("1000", "0.5 on", 5*time.Second)
	if err != nil || len(beep) != Rate/2 {
		t.Fatalf("a beep of 0.5 s: %d samples, %v", len(beep), err)
	}
	ring, err := Tone("400+450", "0.4 on 0.2 off 0.4 on 2.0 off", 3*time.Second)
	if err != nil || len(ring) != 3*Rate {
		t.Fatalf("a repeating tone cut at 3 s: %d samples, %v", len(ring), err)
	}
}

func TestHold(t *testing.T) {
	m := New(Settings{First: 34000, Last: 34999, Prompts: t.TempDir()})
	defer m.Close()
	phone, leg := call(t, m)
	ctx := context.Background()
	if leg.Held() {
		t.Fatal("held from the start")
	}
	// the phone holds: a re-offer of sendonly
	held := phone.local.Reoffer(sdp.Hold)
	if _, err := leg.Reoffer(held.AppendTo(nil)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-leg.Holding():
	case <-time.After(time.Second):
		t.Fatal("no change told")
	}
	if !leg.Held() {
		t.Fatal("not held after sendonly")
	}
	resumed := held.Reoffer(sdp.Resume)
	if _, err := leg.Reoffer(resumed.AppendTo(nil)); err != nil || leg.Held() {
		t.Fatalf("resumed: held %v, %v", leg.Held(), err)
	}
	<-leg.Holding()

	// music on hold: hold.wav, again and again
	writeWAV(t, filepath.Join(m.settings.Prompts, "hold.wav"), 8000, 4000)
	stop := leg.Music()
	recording := filepath.Join(t.TempDir(), "music.wav")
	if _, err := phone.Record(ctx, recording, 1500*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	stop()
	if n := loud(t, recording); n < Rate/2 {
		t.Fatalf("1.5 s of a looping half-second: %d loud samples", n)
	}
}

// TestMovedSourceRebased: a phone that moves (a re-INVITE with a new
// address) and starts its stream afresh under the same SSRC is relayed on
// as one stream, the sequence going on by one with the marker set
// (networking-rtp's Translator.Rebase, R19); without it the far end would
// see the phone's jump.
func TestMovedSourceRebased(t *testing.T) {
	m := New(Settings{First: 35000, Last: 35999})
	defer m.Close()
	socket := func() *net.UDPConn {
		conn, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(loopback, 0)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	offerFrom := func(conn *net.UDPConn, previous *sdp.Session) *sdp.Session {
		offer, err := sdp.Offer(sdp.Local{Address: loopback, Port: int(conn.LocalAddr().(*net.UDPAddr).AddrPort().Port()),
			Audio: []sdp.Codec{sdp.PCMU}, Previous: previous})
		if err != nil {
			t.Fatal(err)
		}
		return offer
	}
	phone, moved, far := socket(), socket(), socket()
	first := offerFrom(phone, nil)
	leg, _, err := m.Answer(first.AppendTo(nil), loopback)
	if err != nil {
		t.Fatal(err)
	}
	defer leg.Close()
	farLeg, _, err := m.Answer(offerFrom(far, nil).AppendTo(nil), loopback)
	if err != nil {
		t.Fatal(err)
	}
	defer farLeg.Close()
	Relay(leg, farLeg)

	to := netip.AddrPortFrom(loopback, leg.session.LocalAddr().Port())
	send := func(from *net.UDPConn, sequence uint16, timestamp uint32) {
		packet := make([]byte, 12+160)
		packet[0], packet[1] = 0x80, 0 // version 2, PCMU
		binary.BigEndian.PutUint16(packet[2:], sequence)
		binary.BigEndian.PutUint32(packet[4:], timestamp)
		binary.BigEndian.PutUint32(packet[8:], 0x1234abcd)
		if _, err := from.WriteToUDPAddrPort(packet, to); err != nil {
			t.Fatal(err)
		}
	}
	type heard struct {
		sequence uint16
		marker   bool
	}
	receive := func() heard {
		buffer := make([]byte, 1500)
		far.SetReadDeadline(time.Now().Add(2 * time.Second))
		for {
			n, err := far.Read(buffer)
			if err != nil {
				t.Fatalf("the far end heard nothing more: %v", err)
			}
			if n >= 12 && buffer[1]&0x7f < 72 { // RTP, not RTCP
				return heard{binary.BigEndian.Uint16(buffer[2:]), buffer[1]&0x80 != 0}
			}
		}
	}
	var last heard
	for i := range 6 {
		send(phone, 100+uint16(i), 160*uint32(i))
		time.Sleep(5 * time.Millisecond)
	}
	last = receive()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		far.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		buffer := make([]byte, 1500)
		n, err := far.Read(buffer)
		if err != nil {
			break
		}
		if n >= 12 && buffer[1]&0x7f < 72 {
			last = heard{binary.BigEndian.Uint16(buffer[2:]), buffer[1]&0x80 != 0}
		}
	}

	// the phone moves, and starts again from another sequence and time
	if _, err := leg.Reoffer(offerFrom(moved, first).AppendTo(nil)); err != nil {
		t.Fatal(err)
	}
	for i := range 4 { // a jump this large is taken once the source goes on from it (RFC 3550 A.1)
		send(moved, 40000+uint16(i), 9000000+160*uint32(i))
		time.Sleep(5 * time.Millisecond)
	}
	if next := receive(); next.sequence != last.sequence+1 || !next.marker {
		t.Fatalf("after the move the far end heard sequence %d (marker %v), after %d: want %d with the marker",
			next.sequence, next.marker, last.sequence, last.sequence+1)
	}
}
