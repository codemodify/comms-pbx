package pbxapi

import (
	"context"
	"errors"
	"time"

	"goframework.io/app-spec/protocol"
)

//go:generate go run goframework.io/app-plugin/stub Config

// ErrInUse is an object others point at, which cannot go until they stop.
var ErrInUse = errors.New("in use")

// ErrConflict is a put of an object changed since it was read: its
// Updated is not the object's any more. Read it again, and redo the change.
var ErrConflict = errors.New("changed meanwhile")

func init() {
	protocol.DeclareErrors(map[string]error{
		"github.com/codemodify/comms-pbx/pbxapi.ErrInUse":    ErrInUse,
		"github.com/codemodify/comms-pbx/pbxapi.ErrConflict": ErrConflict,
	})
}

// Config is a tenant's PBX: the objects an admin configures (FreePBX's
// modules), each of a Kind, and the call flow between them (design D4).
// Admins change their tenant's, operators read it, users read and change
// what is theirs (their extension's forwarding, DND, voicemail PIN).
type Config interface {
	// List is a tenant's objects of a kind ("" for every kind), by kind and
	// name.
	List(ctx context.Context, in ObjectQuery) ([]Object, error)
	Get(ctx context.Context, id string) (Object, error)
	// Put creates an object (without an ID) or replaces one. Defaults are
	// filled in, secrets made when empty; the object as kept comes back.
	// A replacement giving Updated is refused with ErrConflict when the
	// object changed since (an import leaves it zero).
	Put(ctx context.Context, in Object) (Object, error)
	// PutMany puts objects all at once, or none: objects may point at
	// each other (an extension's no-answer to a ring group it is in). An
	// object with an ID no object has is created with it, so an import
	// names its objects.
	PutMany(ctx context.Context, in []Object) ([]Object, error)
	// Delete removes an object nothing points at (ErrInUse otherwise).
	Delete(ctx context.Context, id string) error
	// UsedBy are the objects pointing at id.
	UsedBy(ctx context.Context, id string) ([]Object, error)
	// Check finds what is wrong or odd in a tenant's call flow as a whole:
	// loops that never stop, objects no call reaches, numbers without a
	// route.
	Check(ctx context.Context, tenantID string) ([]Problem, error)
	// Trace says what a call would do, step by step, without placing it.
	Trace(ctx context.Context, in TraceInput) (Trace, error)
}

// Kinds of objects.
const (
	KindExtension     = "extension"
	KindDevice        = "device"
	KindTrunk         = "trunk"
	KindDID           = "did"
	KindInbound       = "inbound"
	KindOutbound      = "outbound"
	KindClassOfServ   = "cos"
	KindRingGroup     = "ringgroup"
	KindIVR           = "ivr"
	KindSchedule      = "schedule"
	KindTimeCondition = "timecondition"
	KindAnnouncement  = "announcement"
	KindVoicemail     = "voicemail"
	KindPrompt        = "prompt"
	KindHTTPLookup    = "httplookup"
	KindProgram       = "program"
)

// Kinds are every kind, in the order UIs show them.
var Kinds = []string{KindExtension, KindDevice, KindRingGroup, KindIVR, KindTimeCondition, KindSchedule,
	KindAnnouncement, KindVoicemail, KindPrompt, KindHTTPLookup, KindProgram,
	KindTrunk, KindDID, KindInbound, KindOutbound, KindClassOfServ}

// Object is one configured thing. Exactly the field of its Kind is set.
// Number is the internal number it is dialled by (extensions, ring
// groups, IVRs), or the DID's E.164 number.
type Object struct {
	ID       string    `json:"id,omitempty"`
	TenantID string    `json:"tenantId"`
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Number   string    `json:"number,omitempty"`
	Disabled bool      `json:"disabled,omitempty"`
	Created  time.Time `json:"created,omitzero"`
	Updated  time.Time `json:"updated,omitzero"`

	Extension     *Extension     `json:"extension,omitempty"`
	Device        *Device        `json:"device,omitempty"`
	Trunk         *Trunk         `json:"trunk,omitempty"`
	DID           *DID           `json:"did,omitempty"`
	Inbound       *InboundRoute  `json:"inbound,omitempty"`
	Outbound      *OutboundRoute `json:"outbound,omitempty"`
	ClassOfServ   *ClassOfServ   `json:"cos,omitempty"`
	RingGroup     *RingGroup     `json:"ringgroup,omitempty"`
	IVR           *IVR           `json:"ivr,omitempty"`
	Schedule      *Schedule      `json:"schedule,omitempty"`
	TimeCondition *TimeCondition `json:"timecondition,omitempty"`
	Announcement  *Announcement  `json:"announcement,omitempty"`
	Voicemail     *Voicemail     `json:"voicemail,omitempty"`
	Prompt        *Prompt        `json:"prompt,omitempty"`
	HTTPLookup    *HTTPLookup    `json:"httplookup,omitempty"`
	Program       *Program       `json:"program,omitempty"`
}

// ObjectQuery picks a tenant's objects.
type ObjectQuery struct {
	TenantID string `json:"tenantId"`
	Kind     string `json:"kind,omitempty"`
}

// Destination is where a call goes next: an object (by ID) of a kind that
// takes calls, DestHangup, or DestExternal (Number dialled out through the
// outbound routes).
type Destination struct {
	Kind   string `json:"kind"`
	ID     string `json:"id,omitempty"`
	Number string `json:"number,omitempty"`
}

// Destination kinds besides the object kinds that take calls (extension,
// ringgroup, ivr, timecondition, announcement, voicemail, httplookup,
// program).
const (
	DestHangup   = "hangup"
	DestExternal = "external"
)

// Extension is a dialable internal number, usually a person's: its devices
// ring together.
type Extension struct {
	// UserID is the user it belongs to: they manage what is theirs.
	UserID       string `json:"userId,omitempty"`
	CallerIDName string `json:"callerIdName,omitempty"`
	// OutboundCallerID is the E.164 number shown outside; the route's or
	// the trunk's when empty.
	OutboundCallerID  string `json:"outboundCallerId,omitempty"`
	EmergencyCallerID string `json:"emergencyCallerId,omitempty"`
	// VoicemailID is its voicemail box, where unanswered calls go by
	// default.
	VoicemailID string `json:"voicemailId,omitempty"`
	RingSeconds int    `json:"ringSeconds,omitempty"`
	// OnNoAnswer, OnBusy, OnUnavailable: the voicemail box, else hang up,
	// when nil.
	OnNoAnswer    *Destination `json:"onNoAnswer,omitempty"`
	OnBusy        *Destination `json:"onBusy,omitempty"`
	OnUnavailable *Destination `json:"onUnavailable,omitempty"`
	// What its user changes: do not disturb, call waiting, forwarding.
	DND             bool   `json:"dnd,omitempty"`
	NoCallWaiting   bool   `json:"noCallWaiting,omitempty"`
	ForwardAlways   string `json:"forwardAlways,omitempty"`
	ForwardBusy     string `json:"forwardBusy,omitempty"`
	ForwardNoAnswer string `json:"forwardNoAnswer,omitempty"`
	// ClassOfServID limits where it may call out; everything but premium
	// when empty.
	ClassOfServID string `json:"cosId,omitempty"`
	Record        string `json:"record,omitempty"` // RecordNever (default), RecordAlways, RecordOnDemand
	Language      string `json:"language,omitempty"`
}

// Recording policies.
const (
	RecordNever    = "never"
	RecordAlways   = "always"
	RecordOnDemand = "ondemand"
)

// Device is a SIP endpoint of an extension: a desk phone, a softphone, a
// UI's phone (design D5).
type Device struct {
	ExtensionID string `json:"extensionId"`
	// Username and Secret are its SIP credentials; made when empty.
	Username string `json:"username,omitempty"`
	Secret   string `json:"secret,omitempty"`
	Type     string `json:"type,omitempty"` // DevicePhone (default), DeviceSoftphone, DeviceWebRTC
	// MAC and Model are a desk phone's, for provisioning.
	MAC   string `json:"mac,omitempty"`
	Model string `json:"model,omitempty"`
	// Codecs in order of preference; DefaultCodecs when empty.
	Codecs []string `json:"codecs,omitempty"`
	// AllowFrom are the networks it may register from (CIDR); anywhere when
	// empty.
	AllowFrom   []string `json:"allowFrom,omitempty"`
	MaxContacts int      `json:"maxContacts,omitempty"`
	// Digest is how its password is checked: DigestAny (SHA-256 and MD5
	// offered, the strongest first), DigestMD5 for phones that give up at
	// SHA-256 instead of skipping it (baresip 1.1.0), DigestSHA256.
	Digest string `json:"digest,omitempty"`
	// Location is where it is, for emergency calls (RAY BAUM's dispatchable
	// location): "100 Main St, floor 2, room 210".
	Location          string `json:"location,omitempty"`
	EmergencyCallerID string `json:"emergencyCallerId,omitempty"`
}

// Device digest algorithms.
const (
	DigestAny    = ""
	DigestMD5    = "md5"
	DigestSHA256 = "sha-256"
)

// Device types.
const (
	DevicePhone     = "phone"
	DeviceSoftphone = "softphone"
	DeviceWebRTC    = "webrtc"
)

// DefaultCodecs are offered in this order when a device or trunk names
// none (design D11's order: G.711 first everywhere).
var DefaultCodecs = []string{"pcmu", "pcma", "g722", "opus"}

// Trunk is a SIP provider or another PBX.
type Trunk struct {
	Mode      string `json:"mode"` // TrunkRegister or TrunkIP
	Host      string `json:"host"`
	Port      int    `json:"port,omitempty"`
	Transport string `json:"transport,omitempty"` // udp (default), tcp, tls
	// Username and Secret authenticate to the provider; AuthUsername when
	// it differs from Username.
	Username     string `json:"username,omitempty"`
	AuthUsername string `json:"authUsername,omitempty"`
	Secret       string `json:"secret,omitempty"`
	FromDomain   string `json:"fromDomain,omitempty"`
	// AllowFrom identify its calls by source network (TrunkIP); its host's
	// addresses when empty.
	AllowFrom []string `json:"allowFrom,omitempty"`
	Codecs    []string `json:"codecs,omitempty"`
	MaxCalls  int      `json:"maxCalls,omitempty"`
	DTMF      string   `json:"dtmf,omitempty"` // rfc4733 (default), info, inband
	// NumberFormat is how it wants numbers: NumberE164 ("+15550100",
	// default), NumberE164NoPlus, NumberNational; CountryCode for the
	// national form ("1", "49").
	NumberFormat string `json:"numberFormat,omitempty"`
	CountryCode  string `json:"countryCode,omitempty"`
	// ICE has pbxd's calls on the trunk run a full ICE agent (RFC 8445),
	// for a far end that runs ICE and ignores a lite agent's (Asterisk
	// with ice_support): host candidates on pbxd's media address, plain
	// RTP to a far end that answers without ICE.
	ICE bool `json:"ice,omitempty"`
}

// Trunk modes and number formats.
const (
	TrunkRegister    = "register"
	TrunkIP          = "ip"
	NumberE164       = "e164"
	NumberE164NoPlus = "e164noplus"
	NumberNational   = "national"
)

// DID is a public number (Object.Number, E.164: "+15550100") reaching the
// tenant through a trunk.
type DID struct {
	TrunkID string `json:"trunkId"`
}

// InboundRoute sends calls to a DID (any DID of the tenant when DIDID is
// empty), from callers matching CallerPattern when given, to Destination.
// The most specific route wins: a DID's over the catch-all, a caller
// pattern's over none.
type InboundRoute struct {
	DIDID          string      `json:"didId,omitempty"`
	CallerPattern  string      `json:"callerPattern,omitempty"`
	CallerIDPrefix string      `json:"callerIdPrefix,omitempty"`
	Destination    Destination `json:"destination"`
}

// OutboundRoute sends dialled numbers matching one of Patterns out through
// Trunks, the first that takes the call. Routes are tried by Order.
type OutboundRoute struct {
	Order    int           `json:"order,omitempty"`
	Patterns []DialPattern `json:"patterns"`
	TrunkIDs []string      `json:"trunkIds"`
	// Category is what the route reaches, for classes of service.
	Category string `json:"category"`
	// CallerID overrides the extension's outbound caller ID.
	CallerID string `json:"callerId,omitempty"`
}

// DialPattern matches what was dialled: Prefix, removed, then Match, in
// FreePBX's notation (X any digit, Z 1-9, N 2-9, [1-5] a set, "." one or
// more of anything, "!" zero or more); Prepend is put before what is sent.
// "9|NXXNXXXXXX" with Prepend "+1": a US number dialled with 9 first.
type DialPattern struct {
	Prefix  string `json:"prefix,omitempty"`
	Match   string `json:"match"`
	Prepend string `json:"prepend,omitempty"`
}

// Categories of outbound calls.
const (
	CategoryLocal         = "local"
	CategoryNational      = "national"
	CategoryMobile        = "mobile"
	CategoryInternational = "international"
	CategoryPremium       = "premium"
	CategoryEmergency     = "emergency"
)

// ClassOfServ is where its extensions may call out. Emergency is always
// allowed (Kari's Law); internal calls are never limited.
type ClassOfServ struct {
	Allowed []string `json:"allowed"`
}

// RingGroup rings several extensions or outside numbers.
type RingGroup struct {
	Strategy        string       `json:"strategy,omitempty"` // RingAll (default), RingHunt, RingMemoryHunt, RingRandom
	Members         []RingMember `json:"members"`
	RingSeconds     int          `json:"ringSeconds,omitempty"`
	ConfirmExternal bool         `json:"confirmExternal,omitempty"`
	CallerIDPrefix  string       `json:"callerIdPrefix,omitempty"`
	OnNoAnswer      Destination  `json:"onNoAnswer"`
}

// RingMember is an extension (by ID) or an outside number.
type RingMember struct {
	ExtensionID string `json:"extensionId,omitempty"`
	Number      string `json:"number,omitempty"`
}

// Ring strategies.
const (
	RingAll        = "all"
	RingHunt       = "hunt"
	RingMemoryHunt = "memoryhunt"
	RingRandom     = "random"
)

// IVR plays a greeting and branches on the digits pressed.
type IVR struct {
	GreetingID string      `json:"greetingId,omitempty"` // a prompt
	Options    []IVROption `json:"options"`
	// DirectDial lets callers dial an extension's number.
	DirectDial     bool        `json:"directDial,omitempty"`
	TimeoutSeconds int         `json:"timeoutSeconds,omitempty"`
	Retries        int         `json:"retries,omitempty"`
	OnTimeout      Destination `json:"onTimeout"`
	OnInvalid      Destination `json:"onInvalid"`
}

// IVROption is the digits pressed and where they lead.
type IVROption struct {
	Digits      string      `json:"digits"`
	Destination Destination `json:"destination"`
}

// Schedule is when something is open: weekly hours in a time zone, less
// closed days (holidays).
type Schedule struct {
	TimeZone string        `json:"timeZone"`
	Weekly   []WeeklyHours `json:"weekly"`
	Closed   []DateRange   `json:"closed,omitempty"`
}

// WeeklyHours are opening hours on some days: Days "mon".."sun", From and
// To "15:04" (To after From; "24:00" for the day's end).
type WeeklyHours struct {
	Days []string `json:"days"`
	From string   `json:"from"`
	To   string   `json:"to"`
}

// DateRange is whole days, From to To inclusive, "2006-01-02".
type DateRange struct {
	From string `json:"from"`
	To   string `json:"to,omitempty"`
	Name string `json:"name,omitempty"`
}

// TimeCondition goes to Open while its schedule is open, to Closed
// otherwise; Override forces either.
type TimeCondition struct {
	ScheduleID string      `json:"scheduleId"`
	Override   string      `json:"override,omitempty"` // "", OverrideOpen, OverrideClosed
	Open       Destination `json:"open"`
	Closed     Destination `json:"closed"`
}

// Overrides of a time condition.
const (
	OverrideOpen   = "open"
	OverrideClosed = "closed"
)

// Announcement plays a prompt, then goes on.
type Announcement struct {
	PromptID  string      `json:"promptId"`
	AllowSkip bool        `json:"allowSkip,omitempty"`
	Then      Destination `json:"then"`
}

// Voicemail is a mailbox: a person's, or a shared one.
type Voicemail struct {
	PIN              string `json:"pin,omitempty"`
	Email            string `json:"email,omitempty"`
	Attach           bool   `json:"attach,omitempty"`
	DeleteAfterEmail bool   `json:"deleteAfterEmail,omitempty"`
	MaxMessages      int    `json:"maxMessages,omitempty"`
	Language         string `json:"language,omitempty"`
}

// Prompt is a recording played to callers; Text is what it says (and
// what text-to-speech makes of it until a recording is uploaded).
type Prompt struct {
	Language string `json:"language,omitempty"`
	Text     string `json:"text,omitempty"`
	File     string `json:"file,omitempty"`
}

// HTTPLookup asks a URL where a call goes (design D4): pbxd sends the
// call's details as JSON, and the answer's "result" picks a Result's
// destination, Default when none matches, OnError when the URL fails.
type HTTPLookup struct {
	URL            string            `json:"url"`
	Headers        map[string]string `json:"headers,omitempty"`
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"`
	Results        []LookupResult    `json:"results,omitempty"`
	Default        Destination       `json:"default"`
	OnError        Destination       `json:"onError"`
}

// LookupResult is a lookup's answer and where it leads.
type LookupResult struct {
	Value       string      `json:"value"`
	Destination Destination `json:"destination"`
}

// Program hands a call to a program that drives it through pbxapi
// (design D4) and returns it, with a result naming one of Results, or not.
type Program struct {
	Program        string            `json:"program"`
	Params         map[string]string `json:"params,omitempty"`
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"`
	Results        []LookupResult    `json:"results,omitempty"`
	OnReturn       Destination       `json:"onReturn"`
	OnError        Destination       `json:"onError"`
}

// Problem is something Check found. Error problems break calls; warnings
// are odd but may be meant.
type Problem struct {
	Severity string   `json:"severity"` // "error" or "warning"
	Objects  []string `json:"objects"`  // the IDs involved
	Message  string   `json:"message"`
}

// TraceInput is a call to trace: to a DID (inbound) from a caller, or
// dialled by an extension (internal or outbound), at a time (now when
// zero); Digits are what the caller would press, in order, at IVRs.
type TraceInput struct {
	TenantID    string    `json:"tenantId"`
	To          string    `json:"to"`
	From        string    `json:"from,omitempty"`
	ExtensionID string    `json:"extensionId,omitempty"`
	At          time.Time `json:"at,omitzero"`
	Digits      []string  `json:"digits,omitempty"`
	// Answer says whether rung extensions answer; nobody does when false,
	// so the trace follows the no-answer paths.
	Answer bool `json:"answer,omitempty"`
}

// Trace is what a call would do.
type Trace struct {
	Steps []TraceStep `json:"steps"`
	// End is how it ends: "answered", "voicemail", "hangup", "external",
	// "program", "loop", "error".
	End string `json:"end"`
}

// TraceStep is one step: the object (if any) and what happened there.
type TraceStep struct {
	ObjectID string `json:"objectId,omitempty"`
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
	Detail   string `json:"detail"`
}
