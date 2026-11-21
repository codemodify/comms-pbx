package sipserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/internal/media"
	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/internal/registrar"
	"github.com/codemodify/comms-pbx/pbxapi"
	sip "goframework.io/networking-sip"
	"goframework.io/networking-sip/dialog"
)

// Calls gives the SIP side a call's engine (internal/service's Engine):
// the tenant's graph and services, the call's record its observer.
type Calls interface {
	// Engine completes call (the calling extension, named by its ID) as it
	// makes the engine.
	Engine(ctx context.Context, call *engine.Call, direction string) (*engine.Engine, error)
	// Mailbox is an extension's voicemail box.
	Mailbox(ctx context.Context, tenantID, extensionID string) (pbxapi.Object, error)
}

// call takes an INVITE from a registered device through the call engine
// (design D14): the caller's leg answered with pbxd's SDP, the
// extensions it reaches rung on every phone registered, numbers outside
// through the outbound routes' trunks, the two legs' media relayed until
// either hangs up.
func (thisRef *Server) call(transaction *sip.ServerTransaction, credential registrar.Credential) {
	request := transaction.Request()
	caller, ctx, done := thisRef.answerLeg(transaction, credential.TenantID, false)
	if caller == nil {
		return
	}
	defer done()
	to := request.URI.User
	if to == VoicemailNumber {
		thisRef.listen(ctx, caller, credential)
		return
	}
	call := engine.Call{TenantID: credential.TenantID, To: to, Extension: &pbxapi.Object{ID: credential.ExtensionID}}
	e, err := thisRef.settings.Calls.Engine(ctx, &call, "internal")
	if err != nil {
		caller.Hangup("failure")
		return
	}
	extension := call.Extension
	caller.domain, caller.name, caller.number, caller.extensionID = request.URI.Host, extension.Name, extension.Number, extension.ID
	caller.outside = extension.Extension.OutboundCallerID
	if slices.Contains(model.EmergencyNumbers, to) && extension.Extension.EmergencyCallerID != "" {
		caller.outside = extension.Extension.EmergencyCallerID
	}
	if thisRef.settings.Log != nil {
		thisRef.settings.Log.Infof("call from %s (%s) to %s", extension.Number, credential.Username, to)
	}
	thisRef.run(ctx, e, caller, call, false)
}

// inbound takes an INVITE from a trunk to one of its tenant's DIDs
// through the inbound routes: the DID from the Request-URI, or from To
// when the provider puts its account there, in E.164.
func (thisRef *Server) inbound(transaction *sip.ServerTransaction, t *trunk) {
	request := transaction.Request()
	settings := t.object.Trunk
	to := request.URI.User
	if to == "" || strings.EqualFold(to, settings.Username) || strings.Trim(to, "+0123456789") != "" {
		if header, err := request.Header.To(); err == nil {
			to = header.URI.User
		}
	}
	did := e164(settings, to)
	from, _ := request.Header.From()
	number := e164(settings, from.URI.User)
	caller, ctx, done := thisRef.answerLeg(transaction, t.object.TenantID, settings.ICE)
	if caller == nil {
		return
	}
	defer done()
	call := engine.Call{TenantID: t.object.TenantID, From: number, To: did}
	e, err := thisRef.settings.Calls.Engine(ctx, &call, "inbound")
	if err != nil {
		caller.Hangup("failure")
		return
	}
	caller.domain = thisRef.domain(t.object.TenantID, transaction.Flow())
	caller.name, caller.number, caller.outside = cmp.Or(from.Display, number), number, number
	if thisRef.settings.Log != nil {
		thisRef.settings.Log.Infof("call from %s through trunk %q to %s", cmp.Or(number, "an unknown caller"), t.object.Name, did)
	}
	thisRef.run(ctx, e, caller, call, true)
}

// answerLeg makes the leg of an INVITE received, its media answered (not
// yet accepted: the engine answers), and a context that ends with its
// dialog; nil when it was refused. done closes its media.
func (thisRef *Server) answerLeg(transaction *sip.ServerTransaction, tenantID string, withICE bool) (*leg, context.Context, func()) {
	request := transaction.Request()
	settings := thisRef.settings
	if settings.Calls == nil || settings.Media == nil {
		_ = transaction.Reply(480, "Calls are not taken yet")
		return nil, nil, nil
	}
	if len(request.Body) == 0 {
		// a late offer (an INVITE without SDP) is answered by the ACK:
		// not taken yet
		_ = transaction.Reply(488, "An offer is needed")
		return nil, nil, nil
	}
	caller := thisRef.newLeg(tenantID)
	d, err := dialog.Answer(transaction, thisRef.dialogSettings(caller))
	if err != nil {
		_ = transaction.Reply(500, "")
		return nil, nil, nil
	}
	caller.setDialog(d)
	answerMedia := settings.Media.Answer
	if withICE {
		answerMedia = settings.Media.AnswerICE // a trunk's that runs ICE (R19)
	}
	m, answer, err := answerMedia(request.Body, thisRef.mediaAddress(transaction.Flow()))
	if err != nil {
		status := 500
		if errors.Is(err, media.ErrNoCodec) {
			status = 488
		}
		_ = d.Reject(status, "")
		return nil, nil, nil
	}
	caller.media, caller.answer = m, answer
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// the caller's CANCEL or BYE ends the dialog, and the call
		select {
		case <-d.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	return caller, ctx, func() {
		cancel()
		m.Close()
	}
}

// run takes a call through the engine from its caller's leg.
func (thisRef *Server) run(ctx context.Context, e *engine.Engine, caller *leg, call engine.Call, inbound bool) {
	e.Dialer = &dialer{server: thisRef, caller: caller, domain: caller.domain}
	e.Bridger = bridger{server: thisRef, observer: e.Observer}
	e.Voicemail = voicemail{server: thisRef, tenantID: call.TenantID}
	if inbound {
		e.Inbound(ctx, caller, call)
	} else {
		e.Internal(ctx, caller, call)
	}
	caller.Hangup("normal")
}

// domain is a tenant's SIP domain, for the INVITEs pbxd sends its phones:
// "<slug>.<Domains.Base>", else the address pbxd is reached at.
func (thisRef *Server) domain(tenantID string, flow sip.Flow) string {
	if slug := thisRef.settings.Directory.Slug(tenantID); slug != "" && thisRef.settings.Domains.Base != "" {
		return slug + "." + thisRef.settings.Domains.Base
	}
	return thisRef.mediaAddress(flow).String()
}

// mediaAddress is the address SDP gives for a leg over flow: the one the
// phone reached pbxd at, as the stack's Contact for the flow names it.
func (thisRef *Server) mediaAddress(flow sip.Flow) netip.Addr {
	if address, err := netip.ParseAddr(thisRef.stack.Contact(flow, "").Host); err == nil && !address.IsUnspecified() {
		return address
	}
	return flow.Local.Addr()
}

// dialogSettings are a leg's dialog's: requests over the flow the phone
// is behind, re-INVITEs answered from its media.
func (thisRef *Server) dialogSettings(l *leg) dialog.Settings {
	return dialog.Settings{
		ByFlow:    true,
		OnRequest: l.request,
	}
}

// leg is a call leg over SIP: the engine's Channel.
type leg struct {
	server   *Server
	tenantID string
	dialog   *dialog.Dialog
	media    *media.Leg
	answer   []byte // the caller's: pbxd's SDP answer, sent with the 200

	// who is on the leg, for the INVITEs made for it (a transfer's) and
	// for transfers it makes; outside is the number it shows through a
	// trunk (an extension's outbound caller ID, an outside caller's own)
	domain, name, number, extensionID, outside string

	refers  chan referral  // REFERs taken, for its bridge
	handoff chan chan *leg // an attended transfer asking its bridge for the other side

	mutex    sync.Mutex
	answered bool
	ringing  bool
	ended    bool
	other    *leg          // the leg it is bridged with
	bridged  chan struct{} // closed once it is first bridged
}

// newLeg is a leg of tenantID's.
func (thisRef *Server) newLeg(tenantID string) *leg {
	return &leg{server: thisRef, tenantID: tenantID, refers: make(chan referral), handoff: make(chan chan *leg), bridged: make(chan struct{})}
}

// setDialog gives the leg its dialog, and keeps it among the legs a
// Replaces can name.
func (thisRef *leg) setDialog(d *dialog.Dialog) {
	thisRef.dialog = d
	thisRef.server.legs.Store(thisRef, struct{}{})
}

func (thisRef *leg) partner() *leg {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	return thisRef.other
}

func (thisRef *leg) setPartner(other *leg) {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	thisRef.other = other
	if other != nil && thisRef.bridged != nil {
		select {
		case <-thisRef.bridged:
		default:
			close(thisRef.bridged)
		}
	}
}

// Answer sends the 200 with pbxd's answer.
func (thisRef *leg) Answer(ctx context.Context) error {
	thisRef.mutex.Lock()
	if thisRef.answered || thisRef.ended {
		thisRef.mutex.Unlock()
		return nil
	}
	thisRef.answered = true
	thisRef.mutex.Unlock()
	return thisRef.dialog.Accept("application/sdp", thisRef.answer)
}

// ring tells the caller the callee rings (180), once.
func (thisRef *leg) ring() {
	thisRef.mutex.Lock()
	if thisRef.ringing || thisRef.answered || thisRef.ended {
		thisRef.mutex.Unlock()
		return
	}
	thisRef.ringing = true
	thisRef.mutex.Unlock()
	_ = thisRef.dialog.Ring(180, "", nil)
}

func (thisRef *leg) Play(ctx context.Context, prompt pbxapi.Object, interruptible bool) (string, error) {
	return thisRef.media.Play(ctx, prompt, interruptible)
}

func (thisRef *leg) Collect(ctx context.Context, max int, timeout time.Duration) (string, error) {
	return thisRef.media.Collect(ctx, max, timeout)
}

// Hangup ends the leg: BYE once answered, else a final failure for the
// cause, once.
func (thisRef *leg) Hangup(cause string) {
	thisRef.mutex.Lock()
	if thisRef.ended {
		thisRef.mutex.Unlock()
		return
	}
	thisRef.ended = true
	answered := thisRef.answered
	thisRef.mutex.Unlock()
	thisRef.server.legs.Delete(thisRef)
	if answered {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = thisRef.dialog.End(ctx)
		return
	}
	status, reason := finalFor(cause)
	_ = thisRef.dialog.Reject(status, reason)
}

// finalFor is the final response for an engine's cause.
func finalFor(cause string) (int, string) {
	switch cause {
	case "not found":
		return 404, ""
	case "forbidden":
		return 403, ""
	case "busy":
		return 486, ""
	case "failure":
		return 500, ""
	}
	return 480, "" // "normal": the call ended without anyone answering
}

// request answers what comes within a leg's dialog: a re-INVITE or UPDATE
// with an offer (hold, resume, a new address) from its media, a REFER
// (a transfer) by its bridge.
func (thisRef *leg) request(d *dialog.Dialog, transaction *sip.ServerTransaction) {
	request := transaction.Request()
	switch request.Method {
	case sip.INVITE, sip.UPDATE:
		if thisRef.media == nil {
			_ = transaction.Reply(491, "")
			return
		}
		body := thisRef.media.Offered()
		if len(request.Body) > 0 {
			answer, err := thisRef.media.Reoffer(request.Body)
			if err != nil {
				_ = d.Respond(transaction, d.NewResponse(transaction, 488, ""))
				return
			}
			body = answer
		} else if request.Method == sip.UPDATE {
			_ = d.Respond(transaction, d.NewResponse(transaction, 200, ""))
			return
		}
		response := d.NewResponse(transaction, 200, "")
		response.Header.Set("Content-Type", "application/sdp")
		response.Body = body
		_ = d.Respond(transaction, response)
	case sip.REFER:
		thisRef.refer(d, transaction)
	case sip.OPTIONS, sip.INFO:
		_ = d.Respond(transaction, d.NewResponse(transaction, 200, ""))
	default:
		_ = d.Respond(transaction, d.NewResponse(transaction, 501, ""))
	}
}

// dialer rings an extension's registered phones, all at once.
type dialer struct {
	server *Server
	caller *leg
	domain string
}

func (thisRef *dialer) Ring(ctx context.Context, call engine.Call, targets []engine.Target, timeout time.Duration) (engine.Channel, error) {
	server := thisRef.server
	type ringing struct {
		binding   registrar.Binding
		extension *pbxapi.Object
	}
	var phones []ringing
	var outside []engine.Target
	for _, target := range targets {
		if target.Trunk != nil {
			if server.trunk(target.Trunk.ID) != nil {
				outside = append(outside, target)
			}
			continue
		}
		for _, b := range server.settings.Location.Extension(target.Extension.ID) {
			phones = append(phones, ringing{b, target.Extension})
		}
	}
	if len(phones) == 0 && len(outside) == 0 {
		return nil, engine.ErrUnavailable
	}
	callee := server.newLeg(thisRef.caller.tenantID)
	callee.domain = thisRef.domain
	offerMedia := server.settings.Media.Offer
	for _, target := range outside {
		if target.Trunk.Trunk.ICE {
			// a trunk that runs ICE (R19): the phones rung beside it
			// take the offer's default address, as phones without ICE do
			offerMedia = server.settings.Media.OfferICE
		}
	}
	m, offer, err := offerMedia(thisRef.caller.media.Address(), thisRef.caller.media)
	if err != nil {
		return nil, engine.ErrUnavailable
	}
	callee.media = m
	forkSettings := server.dialogSettings(callee)
	if len(outside) > 0 {
		forkSettings.Credentials = credentials(outside[0].Trunk.Trunk)
	}
	fork := dialog.NewFork(server.stack, forkSettings)
	added := 0
	for _, target := range outside {
		t := target.Trunk.Trunk
		uri, err := sip.ParseURI(strings.Replace(registrarURI(t), "sip:", "sip:"+target.Number+"@", 1))
		if err != nil {
			continue
		}
		domain := cmp.Or(t.FromDomain, t.Host)
		invite := sip.NewRequest(sip.INVITE, uri)
		from := fmt.Sprintf("<sip:%s@%s>", fromNumber(t, thisRef.caller.outside), domain)
		invite.Header.Add("From", fmt.Sprintf("%q ", thisRef.caller.name)+from)
		invite.Header.Add("P-Asserted-Identity", from)
		invite.Header.Add("To", fmt.Sprintf("<sip:%s@%s>", target.Number, domain))
		invite.Header.Add("Content-Type", "application/sdp")
		invite.Body = offer
		if _, err := fork.Add(ctx, invite, timeout); err == nil {
			added++
		}
	}
	// each extension's phones hunted as RFC 3261 16.6 has it: by their
	// bindings' q, the highest first, those of equal q at once (all at
	// once when no phone gave a q, as most do), the extension's ring time
	// shared among its groups. No redirection is followed: a phone's 3xx
	// would have pbxd call where it says, past the outbound routes.
	hunts := map[string]*hunt{}
	var order []*hunt
	for _, phone := range phones {
		flow, ok := server.stack.Flow(phone.binding.Flow)
		if !ok {
			continue
		}
		uri, err := sip.ParseURI(phone.binding.Contact)
		if err != nil {
			continue
		}
		h := hunts[phone.extension.ID]
		if h == nil {
			aor, err := sip.ParseURI(fmt.Sprintf("sip:%s@%s", phone.extension.Number, thisRef.domain))
			if err != nil {
				continue
			}
			invite := sip.NewRequest(sip.INVITE, aor)
			invite.Header.Add("From", fmt.Sprintf("%q <sip:%s@%s>", thisRef.caller.name, thisRef.caller.number, thisRef.domain))
			invite.Header.Add("To", fmt.Sprintf("<sip:%s@%s>", phone.extension.Number, thisRef.domain))
			invite.Header.Add("Content-Type", "application/sdp")
			invite.Body = offer
			h = &hunt{invite: invite}
			hunts[phone.extension.ID] = h
			order = append(order, h)
		}
		h.targets = append(h.targets, dialog.Target{URI: uri, Q: phone.binding.Q, Options: []sip.Option{sip.Over(flow)}})
	}
	for _, h := range order {
		if err := fork.Hunt(ctx, h.invite, h.targets, h.each(timeout)); err == nil {
			added++
		}
	}
	if added == 0 {
		m.Close()
		return nil, engine.ErrUnavailable
	}
	settled := make(chan struct{})
	go func() {
		for {
			select {
			case progress := <-fork.Progress(): // never closed
				if progress.Response != nil && progress.Response.StatusCode >= 180 && progress.Response.StatusCode < 200 {
					thisRef.caller.ring()
				}
			case <-settled:
				return
			}
		}
	}()
	d, _, response, err := fork.Wait(ctx)
	close(settled)
	if err != nil {
		fork.Cancel()
		m.Close()
		if ctx.Err() == nil && response != nil && (response.StatusCode == 486 || response.StatusCode == 600) {
			return nil, engine.ErrBusy
		}
		return nil, engine.ErrNoAnswer
	}
	callee.setDialog(d)
	callee.answered = true
	for _, phone := range phones {
		if phone.binding.Contact == d.Target().String() {
			callee.name, callee.number, callee.extensionID = phone.extension.Name, phone.extension.Number, phone.extension.ID
		}
	}
	if callee.extensionID == "" && len(phones) > 0 && len(outside) == 0 { // a phone whose Contact changed
		callee.name, callee.number, callee.extensionID = phones[0].extension.Name, phones[0].extension.Number, phones[0].extension.ID
	}
	if callee.extensionID == "" && len(outside) > 0 { // someone outside: a number, not an extension
		remote := d.Remote().URI.User
		callee.name, callee.number, callee.outside = remote, remote, remote
	}
	if err := m.Answered(response.Body); err != nil {
		callee.Hangup("normal")
		m.Close()
		return nil, engine.ErrUnavailable
	}
	return callee, nil
}

// hunt is one extension's phones to ring (dialog's Fork.Hunt, R19): the
// INVITE to its address of record, a target for each binding.
type hunt struct {
	invite  *sip.Request
	targets []dialog.Target
}

// each is how long each group of equal q rings, timeout shared among them.
func (thisRef *hunt) each(timeout time.Duration) time.Duration {
	groups := map[int]bool{}
	for _, target := range thisRef.targets {
		q := target.Q
		if q < 0 || q > 1000 {
			q = 1000 // none given: 1.0
		}
		groups[q] = true
	}
	return timeout / time.Duration(max(len(groups), 1))
}

// bridger joins two SIP legs (transfer.go's bridge) until the call is
// over: its context is the caller's, which a transfer outlives, so the
// bridge follows the legs' dialogs alone. Once it is over, the call's
// record (observer) keeps each leg's audio quality, from its RTP figures.
type bridger struct {
	server   *Server
	observer engine.Observer
}

func (thisRef bridger) Bridge(_ context.Context, a, b engine.Channel) error {
	x, ok1 := a.(*leg)
	y, ok2 := b.(*leg)
	if !ok1 || !ok2 {
		return errors.New("sipserver: legs of another kind")
	}
	thisRef.server.bridge(x, y)
	if thisRef.observer != nil {
		for _, l := range []*leg{x, y} {
			if l.media != nil {
				thisRef.observer.Step(pbxapi.Object{ID: l.extensionID, Name: l.name}, "media", cmp.Or(l.number, "?")+" "+l.media.Quality())
			}
		}
	}
	return nil
}
