// Package pbxapi is the contract between pbxd and everything that drives
// it: the terminal, desktop and web UIs, pbxctl, program nodes and plugins
// (design D4, D9). Every UI action is a call here; nothing reaches the
// store another way.
//
// Who may do what is decided by the caller's role (design D3):
//   - RoleProvider: the whole install, every tenant (users without a tenant);
//   - RoleAdmin: one tenant's configuration;
//   - RoleOperator: one tenant's live calls and queues;
//   - RoleUser: their own calls, voicemail and settings.
//
// A client on pbxd's Unix socket presenting nothing is the machine's own
// administrator and acts as a provider. Elsewhere a client connects
// without a token, calls Auth.SignIn, and connects again with the token
// it got.
//
// The stubs are generated beside this file:
//
//	go generate ./pbxapi
package pbxapi

import (
	"context"
	"errors"
	"time"

	"goframework.io/app-spec/protocol"
)

//go:generate go run goframework.io/app-plugin/stub Auth System Tenants Users Audit
//go:generate go run goframework.io/app-plugin/stub -typescript ../wui/web/src/pbxapi.ts -client app-client-typescript -events Config=Events -states Config=States -constants -values Kinds Auth System Tenants Users Audit Config Live Calls

// Version is the API's version.
const Version = "0.7.0"

// SocketName is pbxd's Unix socket's name in its runtime folder.
const SocketName = "pbxd.sock"

// The errors pbxd's methods return, matched with errors.Is on both sides.
var (
	ErrNotSignedIn    = errors.New("not signed in")
	ErrForbidden      = errors.New("not allowed")
	ErrNotFound       = errors.New("not found")
	ErrExists         = errors.New("already exists")
	ErrInvalid        = errors.New("invalid")
	ErrBadCredentials = errors.New("wrong login or password")
	ErrTooManyTries   = errors.New("too many failed sign-ins, try again later")
)

func init() {
	protocol.DeclareErrors(map[string]error{
		"github.com/codemodify/comms-pbx/pbxapi.ErrNotSignedIn":    ErrNotSignedIn,
		"github.com/codemodify/comms-pbx/pbxapi.ErrForbidden":      ErrForbidden,
		"github.com/codemodify/comms-pbx/pbxapi.ErrNotFound":       ErrNotFound,
		"github.com/codemodify/comms-pbx/pbxapi.ErrExists":         ErrExists,
		"github.com/codemodify/comms-pbx/pbxapi.ErrInvalid":        ErrInvalid,
		"github.com/codemodify/comms-pbx/pbxapi.ErrBadCredentials": ErrBadCredentials,
		"github.com/codemodify/comms-pbx/pbxapi.ErrTooManyTries":   ErrTooManyTries,
	})
}

// Roles.
const (
	RoleProvider = "provider"
	RoleAdmin    = "admin"
	RoleOperator = "operator"
	RoleUser     = "user"
)

// Auth is signing in and out, and who the caller is. (Not "Session": the
// TypeScript stubs import app-client-typescript's Session under that name,
// goframework-gaps.md #12.)
type Auth interface {
	// SignIn checks a login and password and returns a token to connect
	// with. Anyone may call it.
	SignIn(ctx context.Context, in SignInInput) (SignedIn, error)
	// SignOut ends the session the caller connected with: its token stops
	// working at once, on every connection using it.
	SignOut(ctx context.Context) error
	// Me is the caller.
	Me(ctx context.Context) (Me, error)
	// ChangePassword changes the caller's own password.
	ChangePassword(ctx context.Context, in ChangePasswordInput) error
}

// System is the install as a whole.
type System interface {
	// Info is pbxd's version and counts. Any signed-in caller.
	Info(ctx context.Context) (SystemInfo, error)
}

// Tenants are the companies an install serves (design D6). Providers
// manage them; an admin reads their own.
type Tenants interface {
	List(ctx context.Context) ([]Tenant, error)
	Create(ctx context.Context, in TenantInput) (Tenant, error)
	// Update changes Name and Disabled; Slug and ID stay.
	Update(ctx context.Context, in Tenant) (Tenant, error)
	// Delete removes a tenant and everything it owns.
	Delete(ctx context.Context, id string) error
	// Assignments are the DIDs and MACs assigned to a tenant ("" for every
	// tenant's, for providers): what its DIDs and devices may take.
	Assignments(ctx context.Context, tenantID string) ([]Assignment, error)
	// Assign hands keys to a tenant, all or none: ErrExists when one is
	// another tenant's. Providers only.
	Assign(ctx context.Context, in AssignInput) ([]Assignment, error)
	// Unassign takes keys back, all or none: ErrInUse while the tenant's
	// DID or device has one. Providers only.
	Unassign(ctx context.Context, in AssignInput) error
}

// Users are the people who sign in. Providers manage every user; admins
// their tenant's (never a provider); operators read their tenant's.
type Users interface {
	// List is a tenant's users; "" lists the providers.
	List(ctx context.Context, tenantID string) ([]User, error)
	Create(ctx context.Context, in UserInput) (User, error)
	// Update changes DisplayName, Email, Role and Disabled.
	Update(ctx context.Context, in User) (User, error)
	// SetPassword sets another user's password and ends their sessions.
	SetPassword(ctx context.Context, in PasswordInput) error
	Delete(ctx context.Context, id string) error
}

// Audit is the log of every change made through the API.
type Audit interface {
	// List is newest first: providers see everything, admins their
	// tenant's.
	List(ctx context.Context, in AuditQuery) ([]AuditEntry, error)
}

// SignInInput is a login, "alice@acme" (user alice of tenant acme) or
// "admin" (a provider), and its password. Client says what signs in,
// "pbx-tui on host-1", shown in the user's sessions.
type SignInInput struct {
	Login    string `json:"login"`
	Password string `json:"password"`
	Client   string `json:"client,omitempty"`
}

// SignedIn is a new session's token and its user.
type SignedIn struct {
	Token   string    `json:"token"`
	Expires time.Time `json:"expires"`
	User    User      `json:"user"`
}

// Me is the caller: a user, or the machine's administrator on the Unix
// socket (Local, with RoleProvider and no User).
type Me struct {
	Local  bool    `json:"local,omitempty"`
	Role   string  `json:"role"`
	User   *User   `json:"user,omitempty"`
	Tenant *Tenant `json:"tenant,omitempty"`
}

// ChangePasswordInput is the caller's password now and the new one.
type ChangePasswordInput struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// SystemInfo is pbxd as a whole.
type SystemInfo struct {
	Version string    `json:"version"`
	API     string    `json:"api"`
	Started time.Time `json:"started"`
	Tenants int       `json:"tenants"`
	Users   int       `json:"users"`
	Clients int       `json:"clients"`
}

// Tenant is a company served by the install. Slug is its short name in
// logins and SIP domains: lowercase letters, digits and dashes.
type Tenant struct {
	ID       string    `json:"id"`
	Slug     string    `json:"slug"`
	Name     string    `json:"name"`
	Disabled bool      `json:"disabled,omitempty"`
	Created  time.Time `json:"created"`
}

// TenantInput is a new tenant.
type TenantInput struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// The kinds of assignment: what a provider hands out to tenants, install
// wide, and a tenant takes only once assigned.
const (
	AssignDID = "did" // a number the carrier delivers, E.164
	AssignMAC = "mac" // a desk phone the provider ships
)

// Assignment is a DID or a MAC assigned to a tenant.
type Assignment struct {
	Kind     string    `json:"kind"` // AssignDID or AssignMAC
	Key      string    `json:"key"`
	TenantID string    `json:"tenantId"`
	Created  time.Time `json:"created"`
}

// AssignInput is keys of one kind for a tenant: at most MaxAssign at once.
// A DID key may be a block: "+12125550100..199" (the last digits replaced)
// or "+12125550100..+12125550199".
type AssignInput struct {
	TenantID string   `json:"tenantId,omitempty"` // Assign's; Unassign's is the key's
	Kind     string   `json:"kind"`
	Keys     []string `json:"keys"`
}

// MaxAssign bounds an AssignInput's keys, blocks expanded: 10,000 numbers.
const MaxAssign = 10000

// User is a person who signs in. TenantID is empty for providers.
// Username is lowercase letters, digits, dots, dashes and underscores.
type User struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenantId,omitempty"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName,omitempty"`
	Email       string    `json:"email,omitempty"`
	Role        string    `json:"role"`
	Disabled    bool      `json:"disabled,omitempty"`
	Created     time.Time `json:"created"`
}

// UserInput is a new user with their first password.
type UserInput struct {
	TenantID    string `json:"tenantId,omitempty"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName,omitempty"`
	Email       string `json:"email,omitempty"`
	Role        string `json:"role"`
	Password    string `json:"password"`
}

// PasswordInput sets a user's password.
type PasswordInput struct {
	UserID   string `json:"userId"`
	Password string `json:"password"`
}

// AuditQuery picks audit entries: a tenant's ("" for all a caller may
// see), at most Limit (100 by default, 1000 at most), before the entry
// Before (0 for the newest).
type AuditQuery struct {
	TenantID string `json:"tenantId,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Before   int64  `json:"before,omitempty"`
}

// AuditEntry is one change. Actor is "local" or a user's login.
type AuditEntry struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at"`
	Actor    string    `json:"actor"`
	TenantID string    `json:"tenantId,omitempty"`
	Action   string    `json:"action"`
	Object   string    `json:"object"`
	Detail   string    `json:"detail,omitempty"`
}

// The states pbxd keeps for each client (goframework's newest-state
// channel, R13): one for each kind of thing a UI shows, its value the
// Versions of what that client may see of it. A UI takes them
// (client.OnState, the TypeScript client's states) in place of
// ChangedEvent: at each connection the versions as they stand, then each
// newer value, a burst of changes coming as one; it fetches what it shows
// again when a version it had moves.
const (
	TenantsState       = "pbx.tenants"       // the tenants
	UsersState         = "pbx.users"         // the users (for a user, their own)
	ObjectsState       = "pbx.objects"       // the configuration's objects
	RegistrationsState = "pbx.registrations" // the phones registered
	VoicemailState     = "pbx.voicemail"     // the voicemail boxes' messages
	CallsState         = "pbx.calls"         // the call records
)

// Versions are a state's value: for each tenant the client may see ("" for
// the install's own, the providers'), a version that moves at each change.
// Versions start afresh, from pbxd's start time, each time pbxd starts.
type Versions map[string]uint64

// States are the states pbxd keeps, for Describe and the TypeScript stubs.
var States = protocol.States{TenantsState: Versions{}, UsersState: Versions{}, ObjectsState: Versions{},
	RegistrationsState: Versions{}, VoicemailState: Versions{}, CallsState: Versions{}}

// StateOf is the state that changes with a Change's Kind, "" for none.
func StateOf(kind string) string {
	switch kind {
	case "tenant":
		return TenantsState
	case "user":
		return UsersState
	case "object":
		return ObjectsState
	case "registration":
		return RegistrationsState
	case "voicemail":
		return VoicemailState
	case "call":
		return CallsState
	}
	return ""
}

// ChangedEvent is published, with a Change, to every client that may read
// the changed object and takes it. Deprecated: the UIs take the States
// (R13); it stays for the API's other clients until pbxapi 1.0, where it
// is removed (the owner, 2026-11-12).
const ChangedEvent = "pbx.changed"

// Change says what changed: Kind ("tenant", "user"), the object's ID, its
// tenant, and Op ("created", "updated", "deleted").
type Change struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	TenantID string `json:"tenantId,omitempty"`
	Op       string `json:"op"`
}

// Events are the events pbxd publishes, for the TypeScript stubs.
var Events = protocol.Events{ChangedEvent: Change{}, OfferedEvent: CallOffer{}, EndedEvent: CallEnded{}}
