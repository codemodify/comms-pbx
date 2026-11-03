// Package model is the PBX's configuration rules, apart from storage and
// SIP: what makes each kind of object valid (Normalize), the numbers and
// names it claims (Claims), the objects it points at (Refs), the problems of
// a tenant's call flow as a whole (Check), and what a call would do
// (Trace). The call engine follows the same rules when calls are real.
package model

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
	randomx "goframework.io/xtend-random"
)

// EmergencyNumbers are dialled straight out, whatever the class of
// service, and no extension may take them (Kari's Law in the US, and the
// numbers of the EU, the UK, Australia, Japan, China, India).
var EmergencyNumbers = []string{"911", "933", "112", "999", "000", "110", "119", "100", "101", "102", "108"}

// Claim is a name an object takes in a namespace: a dialled number in its
// tenant's dial plan, a DID worldwide, a SIP username in its tenant, a
// phone's MAC worldwide. Two objects never share one.
type Claim struct {
	Scope, Key string
	What       string // for messages: "number 201"
	// Assigned claims are of the install-wide scopes a provider hands out
	// (pbxapi.AssignDID, AssignMAC): a tenant takes only the keys a
	// provider assigned to it.
	Assigned bool
}

// Ref is an object another points at, and the kinds it may be.
type Ref struct {
	ID    string
	Kinds []string
	What  string // for messages: "the voicemail box"
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", pbxapi.ErrInvalid, fmt.Sprintf(format, args...))
}

var (
	internalNumber = regexp.MustCompile(`^[0-9]{2,10}$`)
	e164           = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
	dialable       = regexp.MustCompile(`^\+?[0-9*#]{1,32}$`)
	sipUsername    = regexp.MustCompile(`^[A-Za-z0-9._-]{3,64}$`)
	pin            = regexp.MustCompile(`^[0-9]{4,10}$`)
	ivrDigits      = regexp.MustCompile(`^[0-9*#]{1,4}$`)
	clock          = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$|^24:00$`)
	countryCode    = regexp.MustCompile(`^[1-9][0-9]{0,2}$`)
	hostName       = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
)

var (
	codecs        = []string{"pcmu", "pcma", "g722", "opus"}
	categories    = []string{pbxapi.CategoryLocal, pbxapi.CategoryNational, pbxapi.CategoryMobile, pbxapi.CategoryInternational, pbxapi.CategoryPremium, pbxapi.CategoryEmergency}
	weekdays      = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	callTakers    = []string{pbxapi.KindExtension, pbxapi.KindRingGroup, pbxapi.KindIVR, pbxapi.KindTimeCondition, pbxapi.KindAnnouncement, pbxapi.KindVoicemail, pbxapi.KindHTTPLookup, pbxapi.KindProgram}
	defaultRing   = 25
	defaultTimout = 5
)

// A is word with its indefinite article: "an extension", "a trunk".
func A(word string) string {
	if word != "" && strings.ContainsRune("aeiou", rune(word[0])) {
		return "an " + word
	}
	return "a " + word
}

// TakesCalls says whether objects of kind can be a destination.
func TakesCalls(kind string) bool { return slices.Contains(callTakers, kind) }

// Normalize checks o, fills in its defaults and makes its secrets. o's
// Kind field must be the only one set.
func Normalize(o *pbxapi.Object) error {
	o.Name = strings.TrimSpace(o.Name)
	o.Number = strings.TrimSpace(o.Number)
	if o.Name == "" || len(o.Name) > 200 {
		return invalid("a name has 1 to 200 characters")
	}
	if err := onlyKind(o); err != nil {
		return err
	}
	switch o.Kind {
	case pbxapi.KindExtension, pbxapi.KindRingGroup, pbxapi.KindIVR:
		if o.Number == "" && o.Kind == pbxapi.KindExtension {
			return invalid("an extension has a number")
		}
		if o.Number != "" {
			if !internalNumber.MatchString(o.Number) {
				return invalid("number %q: 2 to 10 digits", o.Number)
			}
			if slices.Contains(EmergencyNumbers, o.Number) {
				return invalid("number %s is an emergency number, dialled straight out", o.Number)
			}
		}
	case pbxapi.KindDID:
		if !e164.MatchString(o.Number) {
			return invalid("a DID's number is E.164: +15550100")
		}
	default:
		if o.Number != "" {
			return invalid("a %s has no number", o.Kind)
		}
	}
	switch o.Kind {
	case pbxapi.KindExtension:
		return normalizeExtension(o.Extension)
	case pbxapi.KindDevice:
		return normalizeDevice(o.Device)
	case pbxapi.KindTrunk:
		return normalizeTrunk(o.Trunk)
	case pbxapi.KindDID:
		if o.DID.TrunkID == "" {
			return invalid("a DID comes through a trunk")
		}
	case pbxapi.KindInbound:
		r := o.Inbound
		if r.CallerPattern != "" {
			if _, err := ParsePattern(pbxapi.DialPattern{Match: r.CallerPattern}); err != nil {
				return err
			}
		}
		return checkDestination("destination", &r.Destination, true)
	case pbxapi.KindOutbound:
		return normalizeOutbound(o.Outbound)
	case pbxapi.KindClassOfServ:
		for _, category := range o.ClassOfServ.Allowed {
			if !slices.Contains(categories, category) {
				return invalid("category %q: %s", category, strings.Join(categories, ", "))
			}
		}
	case pbxapi.KindRingGroup:
		return normalizeRingGroup(o.RingGroup)
	case pbxapi.KindIVR:
		return normalizeIVR(o.IVR)
	case pbxapi.KindSchedule:
		return normalizeSchedule(o.Schedule)
	case pbxapi.KindTimeCondition:
		t := o.TimeCondition
		if t.ScheduleID == "" {
			return invalid("a time condition follows a schedule")
		}
		if t.Override != "" && t.Override != pbxapi.OverrideOpen && t.Override != pbxapi.OverrideClosed {
			return invalid("override %q: open, closed or none", t.Override)
		}
		if err := checkDestination("open", &t.Open, true); err != nil {
			return err
		}
		return checkDestination("closed", &t.Closed, true)
	case pbxapi.KindAnnouncement:
		if o.Announcement.PromptID == "" {
			return invalid("an announcement plays a prompt")
		}
		return checkDestination("then", &o.Announcement.Then, true)
	case pbxapi.KindVoicemail:
		v := o.Voicemail
		if v.PIN != "" && !pin.MatchString(v.PIN) {
			return invalid("a PIN has 4 to 10 digits")
		}
		if err := checkEmail(v.Email); err != nil {
			return err
		}
		v.MaxMessages = orDefault(v.MaxMessages, 100)
		if v.MaxMessages < 1 || v.MaxMessages > 10000 {
			return invalid("max messages: 1 to 10000")
		}
	case pbxapi.KindPrompt:
		p := o.Prompt
		if strings.TrimSpace(p.Text) == "" && p.File == "" {
			return invalid("a prompt has a text or a file")
		}
		if p.Language == "" {
			p.Language = "en"
		}
	case pbxapi.KindHTTPLookup:
		return normalizeLookup(o.HTTPLookup)
	case pbxapi.KindProgram:
		p := o.Program
		if strings.TrimSpace(p.Program) == "" {
			return invalid("a program node names its program")
		}
		p.TimeoutSeconds = orDefault(p.TimeoutSeconds, 600)
		if p.TimeoutSeconds < 1 || p.TimeoutSeconds > 86400 {
			return invalid("timeout: 1 to 86400 seconds")
		}
		if err := checkResults(p.Results); err != nil {
			return err
		}
		if err := checkDestination("on return", &p.OnReturn, true); err != nil {
			return err
		}
		return checkDestination("on error", &p.OnError, true)
	}
	return nil
}

// onlyKind checks that the field of o's Kind is set, and no other.
func onlyKind(o *pbxapi.Object) error {
	set := map[string]bool{
		pbxapi.KindExtension: o.Extension != nil, pbxapi.KindDevice: o.Device != nil, pbxapi.KindTrunk: o.Trunk != nil,
		pbxapi.KindDID: o.DID != nil, pbxapi.KindInbound: o.Inbound != nil, pbxapi.KindOutbound: o.Outbound != nil,
		pbxapi.KindClassOfServ: o.ClassOfServ != nil, pbxapi.KindRingGroup: o.RingGroup != nil, pbxapi.KindIVR: o.IVR != nil,
		pbxapi.KindSchedule: o.Schedule != nil, pbxapi.KindTimeCondition: o.TimeCondition != nil,
		pbxapi.KindAnnouncement: o.Announcement != nil, pbxapi.KindVoicemail: o.Voicemail != nil, pbxapi.KindPrompt: o.Prompt != nil,
		pbxapi.KindHTTPLookup: o.HTTPLookup != nil, pbxapi.KindProgram: o.Program != nil,
	}
	known, ok := set[o.Kind]
	if !ok {
		return invalid("kind %q: %s", o.Kind, strings.Join(pbxapi.Kinds, ", "))
	}
	if !known {
		return invalid("a %s object has its %q field", o.Kind, o.Kind)
	}
	for kind, has := range set {
		if has && kind != o.Kind {
			return invalid("a %s object has no %q field", o.Kind, kind)
		}
	}
	return nil
}

func orDefault(value, fallback int) int {
	if value == 0 {
		return fallback
	}
	return value
}

func checkEmail(email string) error {
	if email != "" && (len(email) > 254 || !strings.Contains(email, "@") || strings.ContainsAny(email, " \t\r\n<>,;")) {
		return invalid("e-mail %q", email)
	}
	return nil
}

func checkNumber(what, number string) error {
	if number != "" && !dialable.MatchString(number) {
		return invalid("%s %q: digits, * and #, with + first for E.164", what, number)
	}
	return nil
}

// checkDestination checks d; required says it must be set.
func checkDestination(what string, d *pbxapi.Destination, required bool) error {
	switch {
	case d.Kind == "" && !required:
		return nil
	case d.Kind == "":
		return invalid("%s: where calls go is missing", what)
	case d.Kind == pbxapi.DestHangup:
		d.ID, d.Number = "", ""
	case d.Kind == pbxapi.DestExternal:
		d.ID = ""
		if d.Number == "" {
			return invalid("%s: an outside destination has a number", what)
		}
		return checkNumber(what, d.Number)
	case TakesCalls(d.Kind):
		d.Number = ""
		if d.ID == "" {
			return invalid("%s: which %s is missing", what, d.Kind)
		}
	default:
		return invalid("%s: %q takes no calls", what, d.Kind)
	}
	return nil
}

func checkCodecs(list *[]string) error {
	if len(*list) == 0 {
		*list = slices.Clone(pbxapi.DefaultCodecs)
	}
	for i, codec := range *list {
		(*list)[i] = strings.ToLower(codec)
		if !slices.Contains(codecs, (*list)[i]) {
			return invalid("codec %q: %s", codec, strings.Join(codecs, ", "))
		}
	}
	return nil
}

func checkNetworks(list []string) error {
	for i, network := range list {
		if prefix, err := netip.ParsePrefix(network); err == nil {
			list[i] = prefix.Masked().String()
		} else if address, err := netip.ParseAddr(network); err == nil {
			list[i] = netip.PrefixFrom(address, address.BitLen()).String()
		} else {
			return invalid("network %q: an address or CIDR", network)
		}
	}
	return nil
}

func normalizeExtension(e *pbxapi.Extension) error {
	e.RingSeconds = orDefault(e.RingSeconds, defaultRing)
	if e.RingSeconds < 5 || e.RingSeconds > 300 {
		return invalid("ring time: 5 to 300 seconds")
	}
	for what, d := range map[string]*pbxapi.Destination{"on no answer": e.OnNoAnswer, "on busy": e.OnBusy, "on unavailable": e.OnUnavailable} {
		if d != nil {
			if err := checkDestination(what, d, true); err != nil {
				return err
			}
		}
	}
	for what, number := range map[string]string{"forward always": e.ForwardAlways, "forward busy": e.ForwardBusy, "forward no answer": e.ForwardNoAnswer} {
		if err := checkNumber(what, number); err != nil {
			return err
		}
	}
	for what, number := range map[string]string{"outbound caller ID": e.OutboundCallerID, "emergency caller ID": e.EmergencyCallerID} {
		if number != "" && !e164.MatchString(number) {
			return invalid("%s %q: E.164, +15550100", what, number)
		}
	}
	switch e.Record {
	case "":
		e.Record = pbxapi.RecordNever
	case pbxapi.RecordNever, pbxapi.RecordAlways, pbxapi.RecordOnDemand:
	default:
		return invalid("record %q: never, always or ondemand", e.Record)
	}
	return nil
}

func normalizeDevice(d *pbxapi.Device) error {
	if d.ExtensionID == "" {
		return invalid("a device belongs to an extension")
	}
	if d.Username == "" {
		d.Username = randomx.String(12, randomx.Lowercase+randomx.Digits)
	}
	if !sipUsername.MatchString(d.Username) {
		return invalid("SIP username %q: 3 to 64 letters, digits, dots, dashes, underscores", d.Username)
	}
	if d.Secret == "" {
		d.Secret = randomx.String(24, randomx.Alphanumeric)
	}
	if len(d.Secret) < 12 || len(d.Secret) > 128 {
		return invalid("a SIP secret has 12 to 128 characters: SIP passwords are guessed all day long")
	}
	switch d.Type {
	case "":
		d.Type = pbxapi.DevicePhone
	case pbxapi.DevicePhone, pbxapi.DeviceSoftphone, pbxapi.DeviceWebRTC:
	default:
		return invalid("device type %q: phone, softphone or webrtc", d.Type)
	}
	if d.MAC != "" {
		mac, err := net.ParseMAC(d.MAC)
		if err != nil {
			return invalid("MAC %q", d.MAC)
		}
		d.MAC = strings.ReplaceAll(mac.String(), ":", "")
	}
	if err := checkCodecs(&d.Codecs); err != nil {
		return err
	}
	if err := checkNetworks(d.AllowFrom); err != nil {
		return err
	}
	d.MaxContacts = orDefault(d.MaxContacts, 1)
	if d.MaxContacts < 1 || d.MaxContacts > 10 {
		return invalid("max contacts: 1 to 10")
	}
	if d.EmergencyCallerID != "" && !e164.MatchString(d.EmergencyCallerID) {
		return invalid("emergency caller ID %q: E.164", d.EmergencyCallerID)
	}
	return nil
}

func normalizeTrunk(t *pbxapi.Trunk) error {
	if t.Mode != pbxapi.TrunkRegister && t.Mode != pbxapi.TrunkIP {
		return invalid("trunk mode %q: register or ip", t.Mode)
	}
	t.Host = strings.TrimSpace(t.Host)
	if !hostName.MatchString(t.Host) && net.ParseIP(t.Host) == nil {
		return invalid("host %q", t.Host)
	}
	switch t.Transport {
	case "":
		t.Transport = "udp"
	case "udp", "tcp", "tls":
	default:
		return invalid("transport %q: udp, tcp or tls", t.Transport)
	}
	if t.Port == 0 {
		t.Port = 5060
		if t.Transport == "tls" {
			t.Port = 5061
		}
	}
	if t.Port < 1 || t.Port > 65535 {
		return invalid("port %d", t.Port)
	}
	if t.Mode == pbxapi.TrunkRegister && (t.Username == "" || t.Secret == "") {
		return invalid("a registering trunk has a username and a secret")
	}
	if err := checkCodecs(&t.Codecs); err != nil {
		return err
	}
	if err := checkNetworks(t.AllowFrom); err != nil {
		return err
	}
	if t.MaxCalls < 0 {
		return invalid("max calls: 0 (no limit) or more")
	}
	switch t.DTMF {
	case "":
		t.DTMF = "rfc4733"
	case "rfc4733", "info", "inband":
	default:
		return invalid("DTMF %q: rfc4733, info or inband", t.DTMF)
	}
	switch t.NumberFormat {
	case "":
		t.NumberFormat = pbxapi.NumberE164
	case pbxapi.NumberE164, pbxapi.NumberE164NoPlus:
	case pbxapi.NumberNational:
		if !countryCode.MatchString(t.CountryCode) {
			return invalid("the national number format needs the country code: 1, 44, 49")
		}
	default:
		return invalid("number format %q: e164, e164noplus or national", t.NumberFormat)
	}
	return nil
}

func normalizeOutbound(r *pbxapi.OutboundRoute) error {
	if len(r.Patterns) == 0 {
		return invalid("an outbound route has dial patterns")
	}
	for _, pattern := range r.Patterns {
		if _, err := ParsePattern(pattern); err != nil {
			return err
		}
	}
	if len(r.TrunkIDs) == 0 {
		return invalid("an outbound route goes through trunks")
	}
	if !slices.Contains(categories, r.Category) {
		return invalid("category %q: %s", r.Category, strings.Join(categories, ", "))
	}
	if r.CallerID != "" && !e164.MatchString(r.CallerID) {
		return invalid("caller ID %q: E.164", r.CallerID)
	}
	return nil
}

func normalizeRingGroup(g *pbxapi.RingGroup) error {
	switch g.Strategy {
	case "":
		g.Strategy = pbxapi.RingAll
	case pbxapi.RingAll, pbxapi.RingHunt, pbxapi.RingMemoryHunt, pbxapi.RingRandom:
	default:
		return invalid("strategy %q: all, hunt, memoryhunt or random", g.Strategy)
	}
	if len(g.Members) == 0 {
		return invalid("a ring group has members")
	}
	for _, member := range g.Members {
		if (member.ExtensionID == "") == (member.Number == "") {
			return invalid("a ring group's member is an extension or an outside number")
		}
		if err := checkNumber("member", member.Number); err != nil {
			return err
		}
	}
	g.RingSeconds = orDefault(g.RingSeconds, defaultRing)
	if g.RingSeconds < 5 || g.RingSeconds > 300 {
		return invalid("ring time: 5 to 300 seconds")
	}
	return checkDestination("on no answer", &g.OnNoAnswer, true)
}

func normalizeIVR(v *pbxapi.IVR) error {
	seen := map[string]bool{}
	for i := range v.Options {
		option := &v.Options[i]
		if !ivrDigits.MatchString(option.Digits) {
			return invalid("option %q: 1 to 4 of 0-9, * and #", option.Digits)
		}
		if seen[option.Digits] {
			return invalid("option %s twice", option.Digits)
		}
		seen[option.Digits] = true
		if err := checkDestination("option "+option.Digits, &option.Destination, true); err != nil {
			return err
		}
	}
	v.TimeoutSeconds = orDefault(v.TimeoutSeconds, defaultTimout)
	if v.TimeoutSeconds < 1 || v.TimeoutSeconds > 60 {
		return invalid("timeout: 1 to 60 seconds")
	}
	if v.Retries < 0 || v.Retries > 10 {
		return invalid("retries: 0 to 10")
	}
	if err := checkDestination("on timeout", &v.OnTimeout, true); err != nil {
		return err
	}
	return checkDestination("on invalid", &v.OnInvalid, true)
}

func normalizeSchedule(s *pbxapi.Schedule) error {
	if s.TimeZone == "" {
		return invalid("a schedule has a time zone: Europe/Berlin, America/New_York")
	}
	if _, err := time.LoadLocation(s.TimeZone); err != nil {
		return invalid("time zone %q", s.TimeZone)
	}
	if len(s.Weekly) == 0 {
		return invalid("a schedule has opening hours")
	}
	for _, hours := range s.Weekly {
		if len(hours.Days) == 0 {
			return invalid("opening hours are on some days")
		}
		for i, day := range hours.Days {
			hours.Days[i] = strings.ToLower(day)
			if !slices.Contains(weekdays, hours.Days[i]) {
				return invalid("day %q: mon, tue, wed, thu, fri, sat, sun", day)
			}
		}
		if !clock.MatchString(hours.From) || !clock.MatchString(hours.To) || hours.From == "24:00" || hours.From >= hours.To {
			return invalid("hours %s-%s: 15:04 to 15:04, the end after the start (split hours past midnight)", hours.From, hours.To)
		}
	}
	for i := range s.Closed {
		closed := &s.Closed[i]
		if closed.To == "" {
			closed.To = closed.From
		}
		from, err1 := time.Parse(time.DateOnly, closed.From)
		to, err2 := time.Parse(time.DateOnly, closed.To)
		if err1 != nil || err2 != nil || to.Before(from) {
			return invalid("closed %s to %s: dates as 2006-01-02, the end not before the start", closed.From, closed.To)
		}
	}
	return nil
}

func normalizeLookup(l *pbxapi.HTTPLookup) error {
	u, err := url.Parse(l.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return invalid("URL %q: http:// or https://", l.URL)
	}
	l.TimeoutSeconds = orDefault(l.TimeoutSeconds, 3)
	if l.TimeoutSeconds < 1 || l.TimeoutSeconds > 30 {
		return invalid("timeout: 1 to 30 seconds (the caller waits)")
	}
	if err := checkResults(l.Results); err != nil {
		return err
	}
	if err := checkDestination("default", &l.Default, true); err != nil {
		return err
	}
	return checkDestination("on error", &l.OnError, true)
}

func checkResults(results []pbxapi.LookupResult) error {
	seen := map[string]bool{}
	for i := range results {
		result := &results[i]
		if result.Value == "" || seen[result.Value] {
			return invalid("result values are given once each")
		}
		seen[result.Value] = true
		if err := checkDestination("result "+result.Value, &result.Destination, true); err != nil {
			return err
		}
	}
	return nil
}

// Claims are the names o takes.
func Claims(o pbxapi.Object) []Claim {
	var claims []Claim
	switch o.Kind {
	case pbxapi.KindExtension, pbxapi.KindRingGroup, pbxapi.KindIVR:
		if o.Number != "" {
			claims = append(claims, Claim{Scope: "dial:" + o.TenantID, Key: o.Number, What: "number " + o.Number})
		}
	case pbxapi.KindDID:
		claims = append(claims, Claim{pbxapi.AssignDID, o.Number, "DID " + o.Number, true})
	case pbxapi.KindDevice:
		claims = append(claims, Claim{Scope: "sip:" + o.TenantID, Key: strings.ToLower(o.Device.Username), What: "SIP username " + o.Device.Username})
		if o.Device.MAC != "" {
			claims = append(claims, Claim{pbxapi.AssignMAC, o.Device.MAC, "MAC " + o.Device.MAC, true})
		}
	}
	return claims
}

// Destinations are o's destinations, with what each is for.
func Destinations(o pbxapi.Object) map[string]pbxapi.Destination {
	out := map[string]pbxapi.Destination{}
	add := func(what string, d *pbxapi.Destination) {
		if d != nil && d.Kind != "" {
			out[what] = *d
		}
	}
	switch o.Kind {
	case pbxapi.KindExtension:
		add("on no answer", o.Extension.OnNoAnswer)
		add("on busy", o.Extension.OnBusy)
		add("on unavailable", o.Extension.OnUnavailable)
	case pbxapi.KindInbound:
		add("destination", &o.Inbound.Destination)
	case pbxapi.KindRingGroup:
		add("on no answer", &o.RingGroup.OnNoAnswer)
	case pbxapi.KindIVR:
		for _, option := range o.IVR.Options {
			add("option "+option.Digits, &option.Destination)
		}
		add("on timeout", &o.IVR.OnTimeout)
		add("on invalid", &o.IVR.OnInvalid)
	case pbxapi.KindTimeCondition:
		add("open", &o.TimeCondition.Open)
		add("closed", &o.TimeCondition.Closed)
	case pbxapi.KindAnnouncement:
		add("then", &o.Announcement.Then)
	case pbxapi.KindHTTPLookup:
		for _, result := range o.HTTPLookup.Results {
			add("result "+result.Value, &result.Destination)
		}
		add("default", &o.HTTPLookup.Default)
		add("on error", &o.HTTPLookup.OnError)
	case pbxapi.KindProgram:
		for _, result := range o.Program.Results {
			add("result "+result.Value, &result.Destination)
		}
		add("on return", &o.Program.OnReturn)
		add("on error", &o.Program.OnError)
	}
	return out
}

// Refs are the objects o points at.
func Refs(o pbxapi.Object) []Ref {
	var refs []Ref
	ref := func(id, what string, kinds ...string) {
		if id != "" {
			refs = append(refs, Ref{ID: id, Kinds: kinds, What: what})
		}
	}
	for what, d := range Destinations(o) {
		if TakesCalls(d.Kind) {
			ref(d.ID, what, d.Kind)
		}
	}
	switch o.Kind {
	case pbxapi.KindExtension:
		ref(o.Extension.VoicemailID, "the voicemail box", pbxapi.KindVoicemail)
		ref(o.Extension.ClassOfServID, "the class of service", pbxapi.KindClassOfServ)
	case pbxapi.KindDevice:
		ref(o.Device.ExtensionID, "the extension", pbxapi.KindExtension)
	case pbxapi.KindDID:
		ref(o.DID.TrunkID, "the trunk", pbxapi.KindTrunk)
	case pbxapi.KindInbound:
		ref(o.Inbound.DIDID, "the DID", pbxapi.KindDID)
	case pbxapi.KindOutbound:
		for _, id := range o.Outbound.TrunkIDs {
			ref(id, "a trunk", pbxapi.KindTrunk)
		}
	case pbxapi.KindRingGroup:
		for _, member := range o.RingGroup.Members {
			ref(member.ExtensionID, "a member", pbxapi.KindExtension)
		}
	case pbxapi.KindIVR:
		ref(o.IVR.GreetingID, "the greeting", pbxapi.KindPrompt)
	case pbxapi.KindTimeCondition:
		ref(o.TimeCondition.ScheduleID, "the schedule", pbxapi.KindSchedule)
	case pbxapi.KindAnnouncement:
		ref(o.Announcement.PromptID, "the prompt", pbxapi.KindPrompt)
	}
	return refs
}
