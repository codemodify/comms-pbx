package media

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	ice "goframework.io/networking-ice"
	rtp "goframework.io/networking-rtp"
	sdp "goframework.io/networking-sdp"
)

// ICE on a leg (R19): a full agent (networking-ice, RFC 8445), for a far
// end that runs ICE and ignores a lite one's (Asterisk with ice_support
// among them): host candidates on the leg's address alone, in pbxd's port
// range, RTP and RTCP as two components; the offerer controls. The leg's
// RTP session runs over the agent's components, which carry nothing until
// a pair is selected. A far end that answers without ICE is sent plain
// RTP from the default candidate's ports (fallBack, a workaround: R76).

// gatherTime bounds a leg's gathering: host candidates only, so it is at
// once in practice.
const gatherTime = 2 * time.Second

// OfferICE is Offer with ICE: the leg's offer carries its agent's
// credentials and candidates, and the agent controls.
func (thisRef *Media) OfferICE(address netip.Addr, like *Leg) (*Leg, []byte, error) {
	leg, err := thisRef.newICELeg(address, true)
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

// AnswerICE is Answer with ICE when the offer has it (a controlled agent
// answering), and Answer as it is when it has none.
func (thisRef *Media) AnswerICE(offer []byte, address netip.Addr) (*Leg, []byte, error) {
	remote, err := sdp.Parse(offer)
	if err != nil {
		return nil, nil, err
	}
	if !offersICE(remote) {
		return thisRef.Answer(offer, address)
	}
	leg, err := thisRef.newICELeg(address, false)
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

// offersICE says whether a description gives ICE credentials, for the
// session or for an audio stream.
func offersICE(description *sdp.Session) bool {
	if description.Attributes.Has("ice-ufrag") {
		return true
	}
	for _, media := range description.Media {
		if media.Type == "audio" && media.Attributes.Has("ice-ufrag") {
			return true
		}
	}
	return false
}

// newICELeg is a leg whose RTP runs over a full agent's two components.
func (thisRef *Media) newICELeg(address netip.Addr, controlling bool) (*Leg, error) {
	if !address.IsValid() || address.IsUnspecified() {
		address = thisRef.settings.Address
	}
	if !address.IsValid() {
		return nil, errors.New("media: no address to give in SDP: set media.address")
	}
	settings := ice.Settings{Controlling: controlling, Components: 2, Addresses: thisRef.settings.ICEAddresses,
		Ports: ice.Range(thisRef.settings.First, thisRef.settings.Last)}
	if len(settings.Addresses) == 0 {
		settings.Addresses = []netip.Addr{address}
	}
	if !slices.Contains(settings.Addresses, address) {
		settings.Public = []netip.Addr{address} // a NAT's, one to one
	}
	agent, err := ice.New(settings)
	if err != nil && len(thisRef.settings.ICEAddresses) == 0 {
		// the leg's address is not this machine's (a NAT's, one to
		// one): the interfaces' candidates, carrying it
		settings.Addresses, settings.Public = nil, []netip.Addr{address}
		agent, err = ice.New(settings)
	}
	if err != nil {
		return nil, fmt.Errorf("media: ICE: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), gatherTime)
	defer cancel()
	if err := agent.Gather(ctx, nil); err != nil {
		agent.Close()
		return nil, fmt.Errorf("media: ICE: %w", err)
	}
	session, err := rtp.NewSession(rtp.Settings{Conn: agent.Conn(1), RTCPConn: agent.Conn(2), ClockRate: Rate})
	if err != nil {
		agent.Close()
		return nil, err
	}
	return &Leg{media: thisRef, address: address, session: session, agent: agent, digits: make(chan rune, 32),
		closed: make(chan struct{}), holding: make(chan struct{}, 1)}, nil
}

// port is where the leg takes RTP: its agent's default candidate's port
// with ICE, its session's otherwise.
func (thisRef *Leg) port() int {
	if thisRef.agent != nil {
		if candidate, ok := thisRef.agent.Default(1); ok {
			return int(candidate.Address.Port())
		}
	}
	return int(thisRef.session.LocalAddr().Port())
}

// withICE adds the agent's credentials and candidates to local.
func (thisRef *Leg) withICE(local sdp.Local) sdp.Local {
	if thisRef.agent != nil {
		local.ICE, local.Candidates = thisRef.agent.SDP()
	}
	return local
}

// agreeICE gives the agent the far end's ICE and starts its checks, once;
// a far end without ICE has the leg fall back to plain RTP. It runs before
// the leg's session is read or shared (at its first agreement).
func (thisRef *Leg) agreeICE(stream *sdp.Stream) error {
	if thisRef.agent == nil || thisRef.checking {
		return nil
	}
	if stream.ICE.Ufrag == "" {
		return thisRef.fallBack()
	}
	if err := thisRef.agent.SetRemote(ice.RemoteFromSDP(stream.ICE, stream.Candidates)); err != nil {
		return fmt.Errorf("media: ICE: %w", err)
	}
	thisRef.checking = true
	agent := thisRef.agent
	go func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-thisRef.closed:
				cancel()
			case <-ctx.Done():
			}
		}()
		_, _ = agent.Connect(ctx) // the session's writes go once a pair is selected
	}()
	return nil
}

// fallBack is the leg of a far end that answered without ICE: its agent
// closed, a plain RTP session on the default candidate's ports, where the
// far end sends (RFC 8445 5.2's default candidate). A port taken
// meanwhile fails the leg.
//
// R76: networking-ice gives no way to keep the agent's default candidate
// as the path to a peer without ICE; this leg rebinds its ports instead.
func (thisRef *Leg) fallBack() error { // R76
	candidate, ok := thisRef.agent.Default(1)
	thisRef.agent.Close()
	thisRef.session.Close()
	thisRef.agent = nil
	if !ok {
		return errors.New("media: ICE: no default candidate")
	}
	// every address, as a plain leg's, on the port the far end was given
	// (the candidate's address may be a NAT's)
	port := int(candidate.Address.Port())
	session, err := rtp.NewSession(rtp.Settings{Ports: rtp.Range(port, port+1), ClockRate: Rate})
	if err != nil {
		return fmt.Errorf("media: ICE: the far end has none, and its port: %w", err)
	}
	thisRef.session = session
	return nil
}
