// Package media is pbxd's media core (design D12's milestone 3), on
// goframework.io's modules (design D13): a Leg is one side of a call, an
// RTP session (networking-rtp) on a port pair from pbxd's range whose
// offer and answer networking-sdp makes and reads. Two legs bridged relay
// each other's packets without decoding (rtp.Translator; the leg rung is
// offered the caller's codec, so G.711 meets G.711 of the same law); a
// leg plays prompts (WAV files read by codecs-container-wav, resampled by
// audio-dsp, encoded by codecs-audio-g711, paced by one rtp.Clock),
// gathers the digits pressed (RFC 4733, rtp's dtmf), and records
// (voicemail) into WAV files.
package media

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
	"goframework.io/audio-dsp/resample"
	"goframework.io/audio-dsp/tones"
	"goframework.io/codecs-audio-g711"
	spec "goframework.io/codecs-audio-spec"
	wav "goframework.io/codecs-container-wav"
	ice "goframework.io/networking-ice"
	rtp "goframework.io/networking-rtp"
	"goframework.io/networking-rtp/dtmf"
	sdp "goframework.io/networking-sdp"
)

// Rate is G.711's, the only one legs run at for now (design D11: G.711
// first; G.722 and Opus come with transcoding).
const Rate = 8000

// frame is one 20 ms packet's samples.
const frame = Rate / 50

// Errors of media.
var (
	ErrNoCodec = errors.New("media: no codec in common")
	ErrClosed  = errors.New("media: the leg is closed")
)

// Settings configure the media core.
type Settings struct {
	// Address is the address written in SDP's c= when the caller gives
	// none: the public address of the PBX behind a NAT.
	Address netip.Addr
	// Ports are the RTP ports' range: 10000 to 20000 by default.
	First, Last int
	// Prompts is the folder a prompt's relative File is found in.
	Prompts string
	// Hold is the music on hold, a WAV file in Prompts ("hold.wav" by
	// default); without it, a held caller hears a short beep every ten
	// seconds.
	Hold string
	// ICEAddresses are where a leg with ICE gathers its host candidates
	// (ice.go): the leg's address by default, else, when that is not this
	// machine's, every interface's, carrying it.
	ICEAddresses []netip.Addr
}

// Media makes legs and paces what they play.
type Media struct {
	settings Settings
	clock    *rtp.Clock
	cancel   context.CancelFunc
	mutex    sync.Mutex
	prompts  map[string][]int16 // a prompt file's samples at Rate, read once
}

// New starts the media core.
func New(settings Settings) *Media {
	if settings.First == 0 {
		settings.First, settings.Last = 10000, 20000
	}
	ctx, cancel := context.WithCancel(context.Background())
	thisRef := &Media{settings: settings, clock: rtp.NewClock(20 * time.Millisecond), cancel: cancel, prompts: map[string][]int16{}}
	go thisRef.clock.Run(ctx)
	return thisRef
}

// Close stops the clock; the legs are their owners' to close.
func (thisRef *Media) Close() { thisRef.cancel() }

// codecs are what a leg offers and answers, in pbxd's order (D11).
func codecs(prefer string) []sdp.Codec {
	list := []sdp.Codec{sdp.PCMU, sdp.PCMA}
	if prefer == sdp.PCMA.Name {
		list = []sdp.Codec{sdp.PCMA}
	} else if prefer == sdp.PCMU.Name {
		list = []sdp.Codec{sdp.PCMU}
	}
	return append(list, sdp.TelephoneEvent(Rate))
}

// Leg is one side of a call's media.
type Leg struct {
	media   *Media
	address netip.Addr
	session *rtp.Session
	local   *sdp.Session

	mutex      sync.Mutex
	stream     *sdp.Stream
	law        g711.Law
	events     uint8 // the payload type telephone events arrive with; 0 for none
	sendEvents uint8 // and are sent with

	relay    atomic.Pointer[rtp.Translator]
	recorder atomic.Pointer[func([]byte)]
	digits   chan rune
	reading  sync.Once
	closed   chan struct{}
	held     bool          // the other side put the leg on hold: it neither takes audio nor sends any worth hearing
	holding  chan struct{} // told each change of held

	agent    *ice.Agent // with ICE (ice.go): the full agent the session runs over; nil without
	checking bool       // its checks started (at the first agreement, before the leg is shared)
	direct   bool       // the far end answered without ICE: the agent sends on its default candidates (Direct)
}

func (thisRef *Media) newLeg(address netip.Addr) (*Leg, error) {
	if !address.IsValid() || address.IsUnspecified() {
		address = thisRef.settings.Address
	}
	if !address.IsValid() {
		return nil, errors.New("media: no address to give in SDP: set media.address")
	}
	session, err := rtp.NewSession(rtp.Settings{Ports: rtp.Range(thisRef.settings.First, thisRef.settings.Last), ClockRate: Rate})
	if err != nil {
		return nil, err
	}
	return &Leg{media: thisRef, address: address, session: session, digits: make(chan rune, 32), closed: make(chan struct{}), holding: make(chan struct{}, 1)}, nil
}

// Answer makes the leg of a call received: offer is the caller's SDP,
// answered at address (the address the caller reached pbxd at). An offer
// without G.711 is ErrNoCodec (488).
func (thisRef *Media) Answer(offer []byte, address netip.Addr) (*Leg, []byte, error) {
	remote, err := sdp.Parse(offer)
	if err != nil {
		return nil, nil, err
	}
	leg, err := thisRef.newLeg(address)
	if err != nil {
		return nil, nil, err
	}
	answer, err := sdp.Answer(remote, leg.localSettings(""))
	if err != nil {
		leg.Close()
		if errors.Is(err, sdp.ErrNotAcceptable) {
			return nil, nil, ErrNoCodec
		}
		return nil, nil, err
	}
	if err := leg.agree(answer, remote); err != nil {
		leg.Close()
		return nil, nil, err
	}
	leg.local = answer
	return leg, answer.AppendTo(nil), nil
}

// Offer makes the leg of a call placed, offering the codec like's leg
// agreed (so that the two relay without transcoding), or pbxd's list.
func (thisRef *Media) Offer(address netip.Addr, like *Leg) (*Leg, []byte, error) {
	leg, err := thisRef.newLeg(address)
	if err != nil {
		return nil, nil, err
	}
	prefer := ""
	if like != nil {
		prefer = like.Codec()
	}
	offer, err := sdp.Offer(leg.localSettings(prefer))
	if err != nil {
		leg.Close()
		return nil, nil, err
	}
	leg.local = offer
	return leg, offer.AppendTo(nil), nil
}

func (thisRef *Leg) localSettings(prefer string) sdp.Local {
	return thisRef.withICE(sdp.Local{Address: thisRef.address, Port: thisRef.port(), Audio: codecs(prefer), PacketTime: 20 * time.Millisecond, Previous: thisRef.local})
}

// Answered takes the answer to the leg's offer.
func (thisRef *Leg) Answered(answer []byte) error {
	remote, err := sdp.Parse(answer)
	if err != nil {
		return err
	}
	return thisRef.agree(thisRef.local, remote)
}

// Reoffer answers an offer within the call (a re-INVITE: hold, resume, a
// new address) and takes what it agrees.
func (thisRef *Leg) Reoffer(offer []byte) ([]byte, error) {
	remote, err := sdp.Parse(offer)
	if err != nil {
		return nil, err
	}
	answer, err := sdp.Answer(remote, thisRef.localSettings(thisRef.Codec()))
	if err != nil {
		if errors.Is(err, sdp.ErrNotAcceptable) {
			return nil, ErrNoCodec
		}
		return nil, err
	}
	if err := thisRef.agree(answer, remote); err != nil {
		return nil, err
	}
	thisRef.local = answer
	return answer.AppendTo(nil), nil
}

// Offered is the description the leg sent last, for an answer to a
// re-INVITE without an offer.
func (thisRef *Leg) Offered() []byte { return thisRef.local.AppendTo(nil) }

// agree sets the session to what an offer and answer agreed, and starts
// reading.
func (thisRef *Leg) agree(local, remote *sdp.Session) error {
	agreement, err := sdp.Negotiate(local, remote)
	if err != nil {
		return err
	}
	stream := agreement.Audio()
	if stream == nil {
		return ErrNoCodec
	}
	var audio *sdp.AgreedCodec
	var events, sendEvents uint8
	var accepted []uint8
	for i, c := range stream.Codecs {
		switch {
		case audio == nil && (c.Name == sdp.PCMU.Name || c.Name == sdp.PCMA.Name):
			audio = &stream.Codecs[i]
			accepted = append(accepted, c.Receive)
		case c.Name == "telephone-event" && c.ClockRate == Rate:
			events, sendEvents = c.Receive, c.Send
			accepted = append(accepted, c.Receive)
		}
	}
	if audio == nil {
		return ErrNoCodec
	}
	if err := thisRef.agreeICE(stream); err != nil {
		return err
	}
	if err := thisRef.session.SetPayload(audio.Send, Rate, accepted); err != nil {
		return err
	}
	thisRef.session.SetRemote(stream.Remote, stream.RemoteRTCP)
	thisRef.mutex.Lock()
	if previous := thisRef.stream; previous != nil && previous.Remote != stream.Remote {
		// the other side moved (a re-INVITE with a new address): what
		// comes from it may start afresh under the same SSRC, so the
		// leg it is relayed to continues its stream anew (R19)
		if relay := thisRef.relay.Load(); relay != nil {
			relay.Rebase()
		}
	}
	thisRef.stream, thisRef.events, thisRef.sendEvents = stream, events, sendEvents
	if held := !stream.Send; held != thisRef.held {
		// sendonly or inactive from the other side, or c=0.0.0.0: on hold
		thisRef.held = held
		select {
		case thisRef.holding <- struct{}{}:
		default:
		}
	}
	thisRef.law = g711.ULaw
	if audio.Name == sdp.PCMA.Name {
		thisRef.law = g711.ALaw
	}
	thisRef.mutex.Unlock()
	thisRef.reading.Do(func() { go thisRef.read() })
	return nil
}

// Address is the address the leg's SDP gives.
func (thisRef *Leg) Address() netip.Addr { return thisRef.address }

// Codec is the audio codec agreed ("PCMU", "PCMA"); "" before.
func (thisRef *Leg) Codec() string {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	if thisRef.stream == nil {
		return ""
	}
	if thisRef.law == g711.ALaw {
		return sdp.PCMA.Name
	}
	return sdp.PCMU.Name
}

// Stats are the leg's RTP figures (networking-rtp's Session.Stats, R19).
func (thisRef *Leg) Stats() rtp.Stats { return thisRef.session.Stats() }

// Quality is the leg's audio as a call's record keeps it: its codec, what
// came and what was lost, the jitter, the round trip and what the far
// end reported of what pbxd sent.
func (thisRef *Leg) Quality() string { return Quality(thisRef.Codec(), thisRef.Stats()) }

// Quality is s, of a leg agreeing codec, in words.
func Quality(codec string, s rtp.Stats) string {
	text := cmp.Or(codec, "no codec") + ": "
	received := s.Received
	if received.Packets == 0 {
		text += "no audio received"
	} else {
		text += fmt.Sprintf("%d packets received", received.Packets)
		if lost := max(received.Lost, 0); received.Expected > 0 {
			text += fmt.Sprintf(", %d lost (%.1f%%)", lost, 100*float64(lost)/float64(received.Expected))
		}
		text += fmt.Sprintf(", jitter %.1f ms", float64(received.Jitter.Microseconds())/1000)
	}
	text += fmt.Sprintf("; %d sent", s.Sent.Packets)
	if !s.Remote.Time.IsZero() {
		text += fmt.Sprintf(", the far end lost %d, jitter %.1f ms", max(s.Remote.Lost, 0), float64(s.Remote.Jitter.Microseconds())/1000)
	}
	if s.RoundTrip > 0 {
		text += fmt.Sprintf("; round trip %.1f ms", float64(s.RoundTrip.Microseconds())/1000)
	}
	return text
}

// read takes every packet: digits to the digits pressed, audio and digits
// to the leg bridged, audio to a recording.
func (thisRef *Leg) read() {
	buffer := make([]byte, 1500)
	receiver := dtmf.NewReceiver(Rate)
	for {
		packet, err := thisRef.session.Read(buffer)
		if err != nil {
			if errors.Is(err, rtp.ErrClosed) {
				return
			}
			continue
		}
		thisRef.mutex.Lock()
		events := thisRef.events
		thisRef.mutex.Unlock()
		if events != 0 && packet.PayloadType == events {
			if report, ok := receiver.Push(packet.Timestamp, packet.Marker, packet.Payload); ok && report.Began {
				select {
				case thisRef.digits <- dtmf.Key(report.Code):
				default: // nobody listens: the oldest kept
				}
			}
		} else if record := thisRef.recorder.Load(); record != nil {
			(*record)(packet.Payload)
		}
		if relay := thisRef.relay.Load(); relay != nil {
			relay.Forward(packet)
		}
	}
}

// Bridge relays a's and b's packets to each other until ctx ends.
func Bridge(ctx context.Context, a, b *Leg) {
	Relay(a, b)
	Relay(b, a)
	<-ctx.Done()
	Unrelay(a)
	Unrelay(b)
}

// Relay sends what from receives on to to, without decoding, its payload
// types mapped by what each agreed, from now on.
func Relay(from, to *Leg) {
	from.mutex.Lock()
	fromStream := from.stream
	from.mutex.Unlock()
	to.mutex.Lock()
	toStream := to.stream
	to.mutex.Unlock()
	if fromStream == nil || toStream == nil {
		return
	}
	translation := sdp.Map(fromStream, toStream)
	from.relay.Store(rtp.NewTranslator(to.session, &translation))
}

// Unrelay stops relaying what from receives.
func Unrelay(from *Leg) { from.relay.Store(nil) }

// Held says whether the other side put the leg on hold.
func (thisRef *Leg) Held() bool {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	return thisRef.held
}

// Holding tells each change of Held.
func (thisRef *Leg) Holding() <-chan struct{} { return thisRef.holding }

// Music plays the music on hold to the leg, again and again, until stop.
func (thisRef *Leg) Music() (stop func()) {
	samples, err := thisRef.media.load(cmp.Or(thisRef.media.settings.Hold, "hold.wav"))
	if err != nil {
		if samples, err = Tone("440", "0.25 on 9.75 off", 10*time.Second); err != nil {
			return func() {}
		}
	}
	thisRef.mutex.Lock()
	law := thisRef.law
	thisRef.mutex.Unlock()
	entry := thisRef.media.clock.Add(thisRef.session, &player{samples: samples, law: law, done: make(chan struct{}), loop: true})
	return entry.Remove
}

// Play plays prompt to the leg; interruptible, the first digit pressed
// stops it and is returned. A prompt without a file (its text not yet
// recorded: there is no text-to-speech) is a second of silence.
func (thisRef *Leg) Play(ctx context.Context, prompt pbxapi.Object, interruptible bool) (string, error) {
	var samples []int16
	if prompt.Prompt != nil && prompt.Prompt.File != "" {
		var err error
		if samples, err = thisRef.media.load(prompt.Prompt.File); err != nil {
			return "", fmt.Errorf("prompt %q: %w", prompt.Name, err)
		}
	} else {
		samples = make([]int16, Rate)
	}
	return thisRef.PlaySamples(ctx, samples, interruptible)
}

// PlayFile plays a WAV file, read each time (a voicemail message, not a
// prompt kept).
func (thisRef *Leg) PlayFile(ctx context.Context, path string, interruptible bool) (string, error) {
	samples, err := readWAV(path)
	if err != nil {
		return "", err
	}
	return thisRef.PlaySamples(ctx, samples, interruptible)
}

// PlaySamples plays samples at Rate.
func (thisRef *Leg) PlaySamples(ctx context.Context, samples []int16, interruptible bool) (string, error) {
	thisRef.mutex.Lock()
	law := thisRef.law
	thisRef.mutex.Unlock()
	done := make(chan struct{})
	source := &player{samples: samples, law: law, done: done}
	entry := thisRef.media.clock.Add(thisRef.session, source)
	defer entry.Remove()
	var digits <-chan rune
	if interruptible {
		digits = thisRef.digits
	}
	select {
	case <-done:
		return "", nil
	case digit := <-digits:
		return string(digit), nil
	case <-thisRef.closed:
		return "", ErrClosed
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// player is a prompt's samples as a clock's source.
type player struct {
	samples []int16
	at      int
	law     g711.Law
	done    chan struct{}
	ended   bool
	loop    bool
}

func (thisRef *player) Next(f *rtp.Frame) bool {
	if thisRef.loop && thisRef.at >= len(thisRef.samples) && len(thisRef.samples) > 0 {
		thisRef.at = 0
	}
	if thisRef.at >= len(thisRef.samples) {
		if !thisRef.ended {
			thisRef.ended = true
			close(thisRef.done)
		}
		return false
	}
	end := min(thisRef.at+frame, len(thisRef.samples))
	var block [frame]int16
	copy(block[:], thisRef.samples[thisRef.at:end]) // the last frame padded with silence
	thisRef.at = end
	f.Payload = slices.Grow(f.Payload, frame)[:frame]
	thisRef.law.Encode(f.Payload, block[:])
	return true
}

// SendDigits sends digits as RFC 4733's events, each 100 ms with 60 ms
// between, and returns once they went.
func (thisRef *Leg) SendDigits(ctx context.Context, digits string) error {
	thisRef.mutex.Lock()
	pt := thisRef.sendEvents
	thisRef.mutex.Unlock()
	if pt == 0 {
		return errors.New("media: the other side takes no telephone events")
	}
	for _, digit := range digits {
		code, ok := dtmf.Code(digit)
		if !ok {
			return fmt.Errorf("media: %q is no digit", digit)
		}
		done := make(chan struct{})
		entry := thisRef.media.clock.Add(thisRef.session, &digitSource{sender: dtmf.NewSender(Rate, 20*time.Millisecond), code: code, pt: pt, done: done})
		select {
		case <-done:
		case <-ctx.Done():
			entry.Remove()
			return ctx.Err()
		}
		entry.Remove()
		select {
		case <-time.After(60 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// digitSource is one digit's event packets as a clock's source.
type digitSource struct {
	sender  *dtmf.Sender
	code    uint8
	pt      uint8
	started bool
	ended   bool
	done    chan struct{}
}

func (thisRef *digitSource) Next(f *rtp.Frame) bool {
	if !thisRef.started {
		thisRef.started = true
		if err := thisRef.sender.Begin(thisRef.code, 10, 100*time.Millisecond, f.Timestamp); err != nil {
			thisRef.ended = true
			close(thisRef.done)
			return false
		}
	}
	payload, timestamp, marker, ok := thisRef.sender.Next(f.Payload[:0])
	if !ok {
		if !thisRef.ended {
			thisRef.ended = true
			close(thisRef.done)
		}
		return false
	}
	f.Payload, f.PayloadType, f.Timestamp, f.Marker = payload, thisRef.pt, timestamp, marker
	return true
}

// Collect gathers up to max digits pressed, until timeout passes without
// one or "#" ends them; "" for none. Digits pressed before (typed ahead
// during a prompt) count.
func (thisRef *Leg) Collect(ctx context.Context, max int, timeout time.Duration) (string, error) {
	pressed := ""
	for len(pressed) < max {
		timer := time.NewTimer(timeout)
		select {
		case digit := <-thisRef.digits:
			timer.Stop()
			if digit == '#' {
				return pressed, nil
			}
			pressed += string(digit)
		case <-timer.C:
			return pressed, nil
		case <-thisRef.closed:
			timer.Stop()
			return pressed, ErrClosed
		case <-ctx.Done():
			timer.Stop()
			return pressed, ctx.Err()
		}
	}
	return pressed, nil
}

// Record writes what the leg hears into a WAV file at path until ctx ends,
// "#" is pressed, or max passes; it gives how long the recording is.
func (thisRef *Leg) Record(ctx context.Context, path string, max time.Duration) (time.Duration, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return 0, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	writer, err := wav.Create(file, wav.Settings{Format: spec.Format{Rate: Rate, Channels: 1, Sample: spec.S16}})
	if err != nil {
		file.Close()
		return 0, err
	}
	thisRef.mutex.Lock()
	law := thisRef.law
	thisRef.mutex.Unlock()
	var mutex sync.Mutex
	var written int
	var failed error
	samples := spec.Frame{Format: spec.Format{Rate: Rate, Channels: 1, Sample: spec.S16}}
	record := func(payload []byte) {
		mutex.Lock()
		defer mutex.Unlock()
		samples.S16 = slices.Grow(samples.S16[:0], len(payload))[:len(payload)]
		samples.Samples = law.Decode(samples.S16, payload)
		if failed == nil {
			failed = writer.WriteFrame(&samples)
			written += samples.Samples
		}
	}
	thisRef.recorder.Store(&record)
	timer := time.NewTimer(max)
	defer timer.Stop()
wait:
	for {
		select {
		case digit := <-thisRef.digits:
			if digit == '#' {
				break wait
			}
		case <-timer.C:
			break wait
		case <-thisRef.closed:
			break wait
		case <-ctx.Done():
			break wait
		}
	}
	thisRef.recorder.Store(nil)
	mutex.Lock()
	defer mutex.Unlock()
	length := time.Duration(written) * time.Second / Rate
	if err := writer.Close(); err != nil && failed == nil {
		failed = err
	}
	if err := file.Close(); err != nil && failed == nil {
		failed = err
	}
	return length, failed
}

// Close closes the leg's session (RTCP's BYE sent).
func (thisRef *Leg) Close() {
	select {
	case <-thisRef.closed:
		return
	default:
		close(thisRef.closed)
	}
	thisRef.relay.Store(nil)
	thisRef.session.Close()
}

// load reads a prompt's WAV file into samples at Rate, mono, once.
func (thisRef *Media) load(name string) ([]int16, error) {
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join(thisRef.settings.Prompts, path)
	}
	thisRef.mutex.Lock()
	samples, ok := thisRef.prompts[path]
	thisRef.mutex.Unlock()
	if ok {
		return samples, nil
	}
	samples, err := readWAV(path)
	if err != nil {
		return nil, err
	}
	thisRef.mutex.Lock()
	thisRef.prompts[path] = samples
	thisRef.mutex.Unlock()
	return samples, nil
}

// Forget drops the prompts read, so that files changed are read again.
func (thisRef *Media) Forget() {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	clear(thisRef.prompts)
}

func readWAV(path string) ([]int16, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader, err := wav.Open(file)
	if err != nil {
		return nil, err
	}
	if err := reader.SetFrameFormat(spec.S16, false); err != nil {
		return nil, err
	}
	rate := reader.Format().Rate
	var chunk spec.Frame
	mono := spec.Frame{Format: spec.Format{Channels: 1, Sample: spec.S16}}
	var samples []int16
	for {
		if err := reader.ReadFrame(&chunk, Rate); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		if err := spec.Convert(&mono, &chunk); err != nil {
			return nil, err
		}
		samples = append(samples, mono.S16[:mono.Samples]...)
	}
	if rate == Rate {
		return samples, nil
	}
	resampler, err := resample.New(resample.Settings{From: rate, To: Rate})
	if err != nil {
		return nil, err
	}
	in := spec.Frame{Format: spec.Format{Rate: rate, Channels: 1, Sample: spec.S16}, Samples: len(samples), S16: samples}
	out := spec.Frame{Format: spec.Format{Rate: Rate, Channels: 1, Sample: spec.S16}}
	if err := resampler.Resample(&out, &in); err != nil {
		return nil, err
	}
	return out.S16[:out.Samples], nil
}

// Tone is a tone as the ITU's list writes it ("1000", "0.5 on": a beep)
// in samples at Rate, made by audio-dsp's generator, at most max long.
func Tone(frequency, cadence string, max time.Duration) ([]int16, error) {
	tone, err := tones.Parse(frequency, cadence)
	if err != nil {
		return nil, err
	}
	generator, err := tones.NewGenerator(tone, spec.Format{Rate: Rate, Channels: 1, Sample: spec.S16})
	if err != nil {
		return nil, err
	}
	var samples []int16
	var chunk spec.Frame
	for limit := int(max * Rate / time.Second); len(samples) < limit && !generator.Done(); {
		if err := generator.Generate(&chunk, min(frame, limit-len(samples))); err != nil {
			return nil, err
		}
		samples = append(samples, chunk.S16[:chunk.Samples]...)
	}
	return samples, nil
}
