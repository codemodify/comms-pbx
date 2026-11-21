package sipserver

import (
	"context"
	"time"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/internal/media"
	"github.com/codemodify/comms-pbx/pbxapi"
	sip "goframework.io/networking-sip"
	"goframework.io/networking-sip/dialog"
)

// referral is a REFER taken on a bridged leg (RFC 3515): its phone asks
// pbxd to send the other side of the call to target, in place of the
// call Replaces names (an attended transfer) or to ring it anew (blind).
type referral struct {
	from     *leg
	target   sip.URI
	replaces *dialog.Replaces
	notifier *dialog.ReferNotifier
}

// refer takes a REFER within a leg's dialog and hands it to the leg's
// bridge.
func (thisRef *leg) refer(d *dialog.Dialog, transaction *sip.ServerTransaction) {
	target, replaces, err := dialog.ParseReferTo(transaction.Request())
	if err != nil {
		_ = d.Respond(transaction, d.NewResponse(transaction, 400, ""))
		return
	}
	// a phone may transfer as soon as it has answered: its 200 can reach
	// the caller before the engine bridges the two legs, so a REFER waits
	// for the first bridge (a while at most, or the dialog's end)
	if thisRef.partner() == nil && thisRef.bridged != nil {
		select {
		case <-thisRef.bridged:
		case <-d.Done():
		case <-time.After(2 * time.Second):
		}
	}
	if thisRef.partner() == nil {
		_ = d.Respond(transaction, d.NewResponse(transaction, 603, "Not in a call"))
		return
	}
	notifier, err := d.AcceptRefer(context.Background(), transaction)
	if err != nil {
		return
	}
	select {
	case thisRef.refers <- referral{from: thisRef, target: target, replaces: replaces, notifier: notifier}:
	case <-time.After(time.Second):
		notify(notifier, 503, "")
	}
}

func notify(notifier *dialog.ReferNotifier, status int, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = notifier.Notify(ctx, status, reason)
}

// bridge relays x's and y's media until either hangs up, then hangs up
// the other, through what happens meanwhile: either side holding (the
// other hears the music on hold), a blind transfer (the other side sent
// on through the call engine), an attended one (the other side bridged
// with the party of the consultation call it replaces).
func (thisRef *Server) bridge(x, y *leg) {
	for x != nil {
		x, y = thisRef.bridgeOnce(x, y)
	}
}

// bridgeOnce bridges x and y until the bridge ends, or is to go on with
// another pair (an attended transfer's).
func (thisRef *Server) bridgeOnce(x, y *leg) (*leg, *leg) {
	var musicX, musicY func() // the music on hold playing to x, to y
	music := func(playing *func(), on bool, to *leg) {
		switch {
		case on && *playing == nil:
			*playing = to.media.Music()
		case !on && *playing != nil:
			(*playing)()
			*playing = nil
		}
	}
	apply := func() {
		x.setPartner(y)
		y.setPartner(x)
		xHeld, yHeld := x.media.Held(), y.media.Held()
		if !xHeld && !yHeld {
			media.Relay(x.media, y.media)
			media.Relay(y.media, x.media)
		} else {
			media.Unrelay(x.media)
			media.Unrelay(y.media)
		}
		music(&musicY, xHeld && !yHeld, y)
		music(&musicX, yHeld && !xHeld, x)
	}
	stop := func() {
		media.Unrelay(x.media)
		media.Unrelay(y.media)
		music(&musicX, false, x)
		music(&musicY, false, y)
		x.setPartner(nil)
		y.setPartner(nil)
	}
	apply()
	for {
		var r referral
		var ack chan *leg
		var handing *leg
		select {
		case <-x.dialog.Done():
		case <-y.dialog.Done():
		case <-x.media.Holding():
			apply()
			continue
		case <-y.media.Holding():
			apply()
			continue
		case r = <-x.refers:
		case r = <-y.refers:
		case ack = <-x.handoff:
			handing = x
		case ack = <-y.handoff:
			handing = y
		}
		stop()
		switch {
		case handing != nil:
			// an attended transfer elsewhere takes the other leg: the
			// consultation call's own leg ends, the other goes on there
			other := y
			if handing == y {
				other = x
			}
			end(handing)
			ack <- other
			return nil, nil
		case r.from == nil:
			end(x)
			end(y)
			return nil, nil
		}
		other := y
		if r.from == y {
			other = x
		}
		if r.replaces == nil {
			notify(r.notifier, 200, "OK")
			end(r.from)
			thisRef.transfer(other, r.from, r.target.User)
			return nil, nil
		}
		if party := thisRef.takeOver(r); party != nil {
			notify(r.notifier, 200, "OK")
			end(r.from)
			return other, party
		}
		apply()
	}
}

// takeOver takes the other party of the call a REFER's Replaces names
// from its bridge (an attended transfer's consultation call), nil when it
// cannot.
func (thisRef *Server) takeOver(r referral) *leg {
	consultation := thisRef.find(*r.replaces)
	if consultation == nil || consultation == r.from || consultation.partner() == nil {
		notify(r.notifier, 481, "")
		return nil
	}
	ack := make(chan *leg, 1)
	select {
	case consultation.handoff <- ack:
	case <-time.After(2 * time.Second):
		notify(r.notifier, 503, "")
		return nil
	}
	select {
	case party := <-ack:
		return party
	case <-time.After(5 * time.Second):
		notify(r.notifier, 503, "")
		return nil
	}
}

// find is the leg of the dialog a Replaces names (RFC 3891: its to-tag
// pbxd's tag, its from-tag the phone's).
func (thisRef *Server) find(r dialog.Replaces) *leg {
	id := sip.DialogID{CallID: r.CallID, Local: r.ToTag, Remote: r.FromTag}
	var found *leg
	thisRef.legs.Range(func(key, _ any) bool {
		if l := key.(*leg); l.dialog != nil && l.dialog.ID() == id {
			found = l
			return false
		}
		return true
	})
	return found
}

// transfer sends a leg on to number through the call engine, as the
// transferor's extension dials it (its class of service applies), and
// keeps the call's record.
func (thisRef *Server) transfer(l, by *leg, number string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-l.dialog.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	call := engine.Call{TenantID: l.tenantID, To: number, Extension: &pbxapi.Object{ID: by.extensionID}}
	e, err := thisRef.settings.Calls.Engine(ctx, &call, "internal")
	if err != nil {
		end(l)
		return
	}
	e.Dialer = &dialer{server: thisRef, caller: l, domain: l.domain}
	e.Bridger = bridger{server: thisRef, observer: e.Observer}
	e.Voicemail = voicemail{server: thisRef, tenantID: l.tenantID}
	if thisRef.settings.Log != nil {
		thisRef.settings.Log.Infof("%s transfers %s to %s", by.number, l.number, number)
	}
	e.Internal(ctx, l, call)
	end(l)
}

// end hangs a leg up and closes its media.
func end(l *leg) {
	l.Hangup("normal")
	l.media.Close()
}
