// Package sipserver is pbxd's SIP side (design D12's milestone 2): a
// goframework.io networking-sip stack whose requests it answers with
// pbxd's policy (internal/registrar): phones register to their tenant's
// domain, prove their device's secret by digest (networking-sip's server,
// SHA-256 and MD5, or the one the device is set to), and are kept in the
// location service with the flow they came over, the only way back to a
// phone behind NAT. Each contact is asked with OPTIONS now and then
// (qualify) whether it is still there. Sources failing digest are banned,
// and every source is held to a rate, by the guard before a message is
// even read past its parse.
//
// A call from a registered phone goes through the call engine (calls.go):
// extensions rung on every phone registered, the media relayed between
// the legs (internal/media).
package sipserver

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/codemodify/comms-pbx/internal/guard"
	"github.com/codemodify/comms-pbx/internal/media"
	"github.com/codemodify/comms-pbx/internal/registrar"
	"github.com/codemodify/comms-pbx/pbxapi"
	email "goframework.io/codecs-text-email"
	sip "goframework.io/networking-sip"
	"goframework.io/networking-sip/dialog"
	"goframework.io/networking-sip/digest"
)

// Registration's bounds.
const (
	// MinExpires is the shortest registration taken (RFC 3261 10.3: 423
	// with Min-Expires below it).
	MinExpires = 60 * time.Second
	// MaxExpires is the longest granted; DefaultExpires a REGISTER's
	// without one.
	MaxExpires     = time.Hour
	DefaultExpires = time.Hour
)

// Settings configure a Server.
type Settings struct {
	// Listen are the SIP listeners, as networking-sip takes them:
	// "udp://:5060", "tcp://:5060", "tls://:5061", "wss://:8089/sip".
	Listen []string
	// Advertise maps a listener to the address a NAT in front shows.
	Advertise map[string]string
	// TLS serves tls:// and wss:// listeners.
	TLS *tls.Config
	// Origins are the web pages allowed to connect over WebSocket.
	Origins []string
	// Domains picks a request's tenant by its domain.
	Domains registrar.Domains
	// Directory, Location and Guard are pbxd's (service.Telephony).
	Directory *registrar.Directory
	Location  *registrar.Location
	Guard     *guard.Guard
	// Qualify is how often each contact is asked with OPTIONS whether it
	// is there: every minute by default, never when negative.
	Qualify time.Duration
	// Changed is told of each tenant whose registrations changed, on a
	// goroutine of its own.
	Changed func(tenantID string)
	// Log tells what happens to the operator.
	Log Log
	// Network is the stack's network: the system's when nil, siptest's
	// in tests.
	Network sip.Network
	// Observe sees every SIP message in and out (a trace).
	Observe func(sip.Event)
	// Calls and Media take calls; without them an INVITE is answered 480.
	// Media is the server's from Start on: Close closes it.
	Calls Calls
	Media *media.Media
	// Voicemail is the folder messages are kept in (internal/mailbox).
	Voicemail string
	// Mail sends e-mail (voicemail's notices), from MailFrom; none when
	// nil.
	Mail     func(ctx context.Context, message *email.Message) error
	MailFrom email.Address
}

// Log is where the server tells what happens.
type Log interface {
	Infof(format string, args ...any)
	Warningf(format string, args ...any)
}

// Server is pbxd's SIP side, running until Close.
type Server struct {
	settings Settings
	stack    *sip.Stack
	digest   *digest.Server
	cancel   context.CancelFunc
	done     chan struct{}
	qualify  sync.Mutex // one qualifying round at a time
	legs     sync.Map   // *leg: the calls' legs, which a Replaces may name

	mwi        subscriptions
	trunkMutex sync.Mutex
	trunks     map[string]*trunk // by ID
	background sync.WaitGroup
}

// Start opens the listeners and serves.
func Start(settings Settings) (*Server, error) {
	if settings.Qualify == 0 {
		settings.Qualify = time.Minute
	}
	thisRef := &Server{settings: settings, done: make(chan struct{})}
	stack, err := sip.New(sip.Settings{
		Listen:    settings.Listen,
		Advertise: settings.Advertise,
		TLS:       settings.TLS,
		Origins:   settings.Origins,
		Network:   settings.Network,
		// phones behind NAT that do not ask for rport still get their
		// answers where they sent from
		ForceRPort: true,
		Incoming: func(_ sip.Message, flow sip.Flow) bool {
			return settings.Guard == nil || settings.Guard.Admit(flow.Remote.Addr())
		},
		Observe: thisRef.observe,
	})
	if err != nil {
		return nil, err
	}
	thisRef.stack = stack
	thisRef.digest = digest.NewServer(digest.Settings{Lookup: thisRef.lookup, AlgorithmsFor: thisRef.algorithms})
	stack.OnRequest(thisRef.request)
	ctx, cancel := context.WithCancel(context.Background())
	thisRef.cancel = cancel
	go thisRef.loop(ctx)
	if settings.Directory != nil {
		thisRef.background.Go(func() { thisRef.syncTrunks(ctx) })
	}
	return thisRef, nil
}

// Listeners are the listeners as configured and the addresses they are
// bound to.
func (thisRef *Server) Listeners() map[string]netip.AddrPort { return thisRef.stack.Listeners() }

// Close stops the server.
func (thisRef *Server) Close() error {
	thisRef.cancel()
	<-thisRef.done
	thisRef.background.Wait() // the trunks unregistered
	err := thisRef.stack.Close()
	if thisRef.settings.Media != nil {
		thisRef.settings.Media.Close()
	}
	return err
}

func (thisRef *Server) changed(tenants ...string) {
	if thisRef.settings.Changed == nil {
		return
	}
	for _, tenant := range tenants {
		go thisRef.settings.Changed(tenant)
	}
}

func (thisRef *Server) observe(event sip.Event) {
	if event.Kind == sip.FlowClosed && thisRef.settings.Location != nil {
		thisRef.changed(thisRef.settings.Location.FlowClosed(event.Flow.ID)...)
	}
	if thisRef.settings.Observe != nil {
		thisRef.settings.Observe(event)
	}
}

// tenant is the tenant a domain names.
func (thisRef *Server) tenant(domain string) (string, bool) {
	slug, err := thisRef.settings.Domains.Tenant(domain)
	if err != nil {
		return "", false
	}
	return thisRef.settings.Directory.Tenant(slug)
}

// lookup gives digest the HA1 of a device's secret: the realm is the
// request's domain, so its tenant's.
func (thisRef *Server) lookup(_ context.Context, _ *sip.Request, username, realm string, algorithm digest.Algorithm) (string, bool, error) {
	tenantID, ok := thisRef.tenant(realm)
	if !ok {
		return "", false, nil
	}
	credential, err := thisRef.settings.Directory.Lookup(tenantID, username)
	if err != nil {
		return "", false, nil
	}
	if !offers(credential.Digest, algorithm) {
		return "", false, nil
	}
	return digest.HA1(algorithm, credential.Username, realm, credential.Secret), true, nil
}

// algorithms are those offered the device a request comes from, as its
// From names it: some phones give up at an algorithm they do not know
// instead of skipping it.
func (thisRef *Server) algorithms(request *sip.Request) []digest.Algorithm {
	from, err := request.Header.From()
	if err != nil {
		return nil
	}
	tenantID, ok := thisRef.tenant(request.URI.Host)
	if !ok {
		return nil
	}
	credential, err := thisRef.settings.Directory.Lookup(tenantID, from.URI.User)
	if err != nil {
		return nil // the defaults: an unknown user is challenged as a known one is
	}
	switch credential.Digest {
	case pbxapi.DigestMD5:
		return []digest.Algorithm{digest.MD5}
	case pbxapi.DigestSHA256:
		return []digest.Algorithm{digest.SHA256}
	}
	return nil
}

func offers(setting string, algorithm digest.Algorithm) bool {
	switch setting {
	case pbxapi.DigestMD5:
		return algorithm == digest.MD5 || algorithm == digest.MD5Sess
	case pbxapi.DigestSHA256:
		return algorithm == digest.SHA256 || algorithm == digest.SHA256Sess
	}
	return true
}

// request answers each request outside the stack's own handling.
func (thisRef *Server) request(transaction *sip.ServerTransaction) {
	request := transaction.Request()
	switch request.Method {
	case sip.OPTIONS:
		// a phone's keep-alive, a peer's qualify: answered without asking
		// who, as every PBX does
		response := transaction.NewResponse(200, "")
		response.Header.Add("Allow", "INVITE, ACK, CANCEL, BYE, OPTIONS, REGISTER")
		_ = transaction.Respond(response)
		return
	}
	if dialog.Stray(transaction) {
		return
	}
	if t := thisRef.trunkFrom(transaction.Flow()); t != nil && !thisRef.isDevice(request) {
		// a provider's request: not challenged (trunks are known by
		// address), INVITEs to the tenant's DIDs
		if request.Method == sip.INVITE {
			thisRef.inbound(transaction, t)
		} else {
			_ = transaction.Reply(501, "")
		}
		return
	}
	if _, ok := thisRef.tenant(request.URI.Host); !ok {
		_ = transaction.Reply(404, "No such domain")
		return
	}
	credential, ok := thisRef.authenticate(transaction)
	if !ok {
		return
	}
	switch request.Method {
	case sip.REGISTER:
		thisRef.register(transaction, credential)
	case sip.INVITE:
		thisRef.call(transaction, credential)
	case sip.SUBSCRIBE:
		if dialog.ParseEvent(request.Header.Get("Event")).Package == "message-summary" {
			thisRef.subscribe(transaction, credential)
			return
		}
		_ = transaction.Reply(489, "")
	default:
		_ = transaction.Reply(501, "")
	}
}

// isDevice says whether a request names one of a tenant's devices in From
// at the tenant's domain: a phone's, even from a trunk's address.
func (thisRef *Server) isDevice(request *sip.Request) bool {
	tenantID, ok := thisRef.tenant(request.URI.Host)
	if !ok {
		return false
	}
	from, err := request.Header.From()
	if err != nil {
		return false
	}
	_, err = thisRef.settings.Directory.Lookup(tenantID, from.URI.User)
	return err == nil
}

// authenticate checks a request's digest answer and its source, counting
// every failure against the source; false when it was answered. A wrong
// answer is counted before its 401 leaves (digest's Check, not
// Authenticate, which answers first): the source that hears its third
// refusal is banned by then, and its next message is not read.
func (thisRef *Server) authenticate(transaction *sip.ServerTransaction) (registrar.Credential, bool) {
	request := transaction.Request()
	source := transaction.Flow().Remote.Addr()
	identity, refusal, err := thisRef.digest.Check(transaction.Context(), request)
	if err != nil {
		_ = transaction.Reply(500, "")
		return registrar.Credential{}, false
	}
	if refusal != nil {
		if failure(refusal.Reason) {
			thisRef.failed(source, fmt.Sprintf("SIP %s for %q: %v", request.Method, digestUser(request), reason(refusal.Reason)))
		}
		response := transaction.NewResponse(refusal.Status, "")
		refusal.Apply(response)
		_ = transaction.Respond(response)
		return registrar.Credential{}, false
	}
	tenantID, _ := thisRef.tenant(identity.Realm)
	credential, err := thisRef.settings.Directory.Lookup(tenantID, identity.Username)
	if err != nil { // the device went between the lookup and now
		_ = transaction.Reply(403, "")
		return registrar.Credential{}, false
	}
	if !credential.Allows(source) {
		thisRef.failed(source, fmt.Sprintf("SIP %s for %q from a network the device may not use", request.Method, identity.Username))
		_ = transaction.Reply(403, "Not from this network")
		return registrar.Credential{}, false
	}
	if thisRef.settings.Guard != nil {
		thisRef.settings.Guard.Succeeded(source)
	}
	return credential, true
}

// failure says whether a digest refusal is a wrong answer (a guess), not
// a first challenge or a stale nonce, which phones answer by themselves.
func failure(err error) bool {
	return errors.Is(err, digest.ErrUnknownUser) || errors.Is(err, digest.ErrWrongResponse) ||
		errors.Is(err, digest.ErrReplay) || errors.Is(err, digest.ErrForeignNonce)
}

func reason(err error) error {
	for _, known := range []error{digest.ErrUnknownUser, digest.ErrWrongResponse, digest.ErrReplay, digest.ErrForeignNonce} {
		if errors.Is(err, known) {
			if known == digest.ErrUnknownUser {
				return digest.ErrWrongResponse // told apart nowhere, logs included
			}
			return known
		}
	}
	return err
}

func digestUser(request *sip.Request) string {
	if credentials, err := digest.ParseCredentials(request.Header.Get("Authorization")); err == nil {
		return credentials.Username
	}
	return ""
}

func (thisRef *Server) failed(source netip.Addr, why string) {
	if thisRef.settings.Guard != nil {
		thisRef.settings.Guard.Failed(source, why)
	}
	if thisRef.settings.Log != nil {
		thisRef.settings.Log.Warningf("%s: %s", source, why)
	}
}

// register binds, refreshes, removes or lists a device's contacts.
func (thisRef *Server) register(transaction *sip.ServerTransaction, credential registrar.Credential) {
	request := transaction.Request()
	register, err := dialog.ParseRegister(request, DefaultExpires)
	if err != nil {
		_ = transaction.Reply(400, "")
		return
	}
	if aorTenant, _ := thisRef.tenant(register.AOR.Host); aorTenant != credential.TenantID || !strings.EqualFold(register.AOR.User, credential.Username) {
		// a device registers its own address, not another's
		thisRef.failed(transaction.Flow().Remote.Addr(), fmt.Sprintf("SIP REGISTER of %s by %q", register.AOR.String(), credential.Username))
		_ = transaction.Reply(403, "Not this device's address")
		return
	}
	location := thisRef.settings.Location
	switch {
	case register.Wildcard:
		location.Unregister(credential.DeviceID)
	case !register.Fetch:
		for _, b := range register.Bindings {
			if b.Expires > 0 && b.Expires < MinExpires {
				_ = dialog.IntervalTooBrief(transaction, MinExpires)
				return
			}
		}
		now := time.Now()
		flow := transaction.Flow()
		for _, b := range register.Bindings {
			location.Register(registrar.Binding{
				TenantID: credential.TenantID, DeviceID: credential.DeviceID, ExtensionID: credential.ExtensionID,
				Contact: b.Contact.URI.String(), Q: b.Q, Flow: flow.ID, Source: flow.Remote,
				Transport: strings.ToLower(string(flow.Transport)), UserAgent: request.Header.Get("User-Agent"),
				InstanceID: b.Instance, RegID: b.RegID, Expires: now.Add(min(b.Expires, MaxExpires)),
			}, credential.MaxContacts)
		}
	}
	if err := register.Accept(transaction, held(location.Device(credential.DeviceID))); err != nil {
		return
	}
	if !register.Fetch {
		thisRef.changed(credential.TenantID)
	}
}

// held are a device's bindings as a REGISTER's 200 lists them.
func held(bindings []registrar.Binding) []dialog.Binding {
	var out []dialog.Binding
	for _, b := range bindings {
		uri, err := sip.ParseURI(b.Contact)
		if err != nil {
			continue
		}
		contact := sip.NameAddr{URI: uri}
		if b.InstanceID != "" {
			contact.Params = contact.Params.Set("+sip.instance", `"`+b.InstanceID+`"`)
		}
		if b.RegID != 0 {
			contact.Params = contact.Params.Set("reg-id", fmt.Sprint(b.RegID))
		}
		if b.Q >= 0 {
			contact.Params = contact.Params.Set("q", fmt.Sprintf("%d.%03d", b.Q/1000, b.Q%1000))
		}
		out = append(out, dialog.Binding{Contact: contact, Until: b.Expires, Q: b.Q, Instance: b.InstanceID, RegID: b.RegID})
	}
	return out
}

// loop forgets lapsed registrations and qualifies the contacts, each
// Qualify.
func (thisRef *Server) loop(ctx context.Context) {
	defer close(thisRef.done)
	period := thisRef.settings.Qualify
	if period < 0 {
		period = time.Minute
	}
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if thisRef.settings.Location == nil {
			continue
		}
		thisRef.changed(thisRef.settings.Location.Expire()...)
		if thisRef.settings.Qualify > 0 {
			thisRef.QualifyAll(ctx)
		}
	}
}

// QualifyAll asks every registered contact with OPTIONS, over the flow it
// registered on, whether it is there, 32 at a time, and records what
// each answer, or its absence, says.
func (thisRef *Server) QualifyAll(ctx context.Context) {
	thisRef.qualify.Lock()
	defer thisRef.qualify.Unlock()
	location := thisRef.settings.Location
	slots := make(chan struct{}, 32)
	var wait sync.WaitGroup
	var mutex sync.Mutex
	var tenants []string
	for _, b := range location.All() {
		slots <- struct{}{}
		wait.Go(func() {
			defer func() { <-slots }()
			reachable, roundTrip := thisRef.ping(ctx, b)
			if location.Qualified(b.DeviceID, b.Contact, reachable, roundTrip) {
				if !reachable && thisRef.settings.Log != nil {
					thisRef.settings.Log.Warningf("%s (%s) does not answer", b.Contact, b.Source)
				}
				mutex.Lock()
				if !slices.Contains(tenants, b.TenantID) {
					tenants = append(tenants, b.TenantID)
				}
				mutex.Unlock()
			}
		})
	}
	wait.Wait()
	thisRef.changed(tenants...)
}

func (thisRef *Server) ping(ctx context.Context, b registrar.Binding) (bool, time.Duration) {
	flow, ok := thisRef.stack.Flow(b.Flow)
	if !ok {
		return false, 0
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	from := "<" + thisRef.stack.Contact(flow, "pbxd").String() + ">"
	roundTrip, _, err := dialog.Qualify(ctx, thisRef.stack, b.Contact, from, sip.Over(flow))
	if err != nil {
		return false, 0
	}
	return true, roundTrip
}
