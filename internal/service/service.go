// Package service is pbxd's implementation of pbxapi: who the caller is,
// what their role lets them do, the store underneath, the audit log and the
// change events. The daemon offers its APIs to clients (Session, System,
// Tenants, Users, Audit) and asks it to admit them (Admit).
package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/auth"
	"github.com/codemodify/comms-pbx/internal/store"
	"github.com/codemodify/comms-pbx/pbxapi"
	"goframework.io/app-spec/kit/clienthost"
)

// SessionLifetime is how long a token works.
const SessionLifetime = 30 * 24 * time.Hour

// Clients are the connected clients, which the service tells of changes
// and closes when their session ends: pbxd's *clienthost.Clients.
type Clients interface {
	Clients() []*clienthost.Client
}

// Service implements pbxapi over a store.
type Service struct {
	store    *store.Store
	version  string
	started  time.Time
	clients  Clients
	throttle *throttle
	now      func() time.Time

	telephony Telephony
}

// New returns the service over store; version is pbxd's.
func New(store *store.Store, version string) *Service {
	return &Service{store: store, version: version, started: time.Now().UTC(), throttle: newThrottle(), now: time.Now}
}

// SetClients gives the service the connected clients, once they exist.
func (thisRef *Service) SetClients(clients Clients) { thisRef.clients = clients }

// The APIs, each a value of its own because their method names overlap.
func (thisRef *Service) Auth() pbxapi.Auth       { return authAPI{thisRef} }
func (thisRef *Service) System() pbxapi.System   { return systemAPI{thisRef} }
func (thisRef *Service) Tenants() pbxapi.Tenants { return tenantsAPI{thisRef} }
func (thisRef *Service) Users() pbxapi.Users     { return usersAPI{thisRef} }
func (thisRef *Service) Audit() pbxapi.Audit     { return auditAPI{thisRef} }

// Identities a client may be admitted with, besides clienthost's
// LocalIdentity.
const (
	anonymous     = "anonymous"
	sessionPrefix = "session:"
)

// Admit is pbxd's ClientsConfig.Admit: a client presenting a token comes in
// as its session; one presenting nothing comes in as the machine's
// administrator on the Unix socket, as anonymous (who may only sign in)
// anywhere else. A token that does not open a live session is refused.
//
// pbxd does not use ClientsConfig.Local, which admits clients of ws://
// loopback listeners too: behind a reverse proxy on the same machine those
// are anyone (goframework-gaps.md #11). A Unix socket's client is known by
// its address, which is never a host and port.
func (thisRef *Service) Admit(credentials clienthost.Credentials) (string, error) {
	if credentials.Token == "" {
		if _, _, err := net.SplitHostPort(credentials.Address); err != nil {
			return clienthost.LocalIdentity, nil
		}
		return anonymous, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := thisRef.store.SessionByDigest(ctx, auth.Digest(credentials.Token))
	if err != nil {
		return "", pbxapi.ErrNotSignedIn
	}
	if _, _, err := thisRef.live(ctx, session); err != nil {
		return "", err
	}
	return sessionPrefix + session.ID, nil
}

// principal is who calls.
type principal struct {
	local     bool
	role      string
	tenantID  string // "" for providers
	tenant    pbxapi.Tenant
	user      pbxapi.User
	sessionID string
}

func (thisRef principal) provider() bool { return thisRef.role == pbxapi.RoleProvider }

// actor names the principal in the audit log.
func (thisRef principal) actor() string {
	if thisRef.local {
		return clienthost.LocalIdentity
	}
	return login(thisRef.user.Username, thisRef.tenant.Slug)
}

// login is how a user signs in: "alice@acme", or "admin" for a provider.
func login(username, slug string) string {
	if slug == "" {
		return username
	}
	return username + "@" + slug
}

// caller is who makes the call in ctx; ErrNotSignedIn for anonymous ones.
func (thisRef *Service) caller(ctx context.Context) (principal, error) {
	client := clienthost.ClientOf(ctx)
	if client == nil {
		return principal{}, pbxapi.ErrNotSignedIn
	}
	return thisRef.principalOf(ctx, client.Identity())
}

func (thisRef *Service) principalOf(ctx context.Context, identity string) (principal, error) {
	if identity == clienthost.LocalIdentity {
		return principal{local: true, role: pbxapi.RoleProvider}, nil
	}
	id, ok := strings.CutPrefix(identity, sessionPrefix)
	if !ok {
		return principal{}, pbxapi.ErrNotSignedIn
	}
	session, err := thisRef.store.SessionByID(ctx, id)
	if err != nil {
		return principal{}, pbxapi.ErrNotSignedIn
	}
	user, tenant, err := thisRef.live(ctx, session)
	if err != nil {
		return principal{}, err
	}
	return principal{role: user.Role, tenantID: user.TenantID, tenant: tenant, user: user, sessionID: session.ID}, nil
}

// live is session's user and their tenant (none for a provider) when the
// session has not expired and neither the user nor the tenant is disabled.
func (thisRef *Service) live(ctx context.Context, session store.Session) (pbxapi.User, pbxapi.Tenant, error) {
	if thisRef.now().After(session.Expires) {
		return pbxapi.User{}, pbxapi.Tenant{}, pbxapi.ErrNotSignedIn
	}
	user, err := thisRef.store.User(ctx, session.UserID)
	if err != nil || user.Disabled {
		return pbxapi.User{}, pbxapi.Tenant{}, pbxapi.ErrNotSignedIn
	}
	var tenant pbxapi.Tenant
	if user.TenantID != "" {
		tenant, err = thisRef.store.Tenant(ctx, user.TenantID)
		if err != nil || tenant.Disabled {
			return pbxapi.User{}, pbxapi.Tenant{}, pbxapi.ErrNotSignedIn
		}
	}
	return user, tenant, nil
}

// manages says whether p administers tenantID ("" being the install).
func (thisRef principal) manages(tenantID string) bool {
	return thisRef.provider() || (thisRef.role == pbxapi.RoleAdmin && tenantID != "" && thisRef.tenantID == tenantID)
}

// sees says whether p reads tenantID's people and configuration.
func (thisRef principal) sees(tenantID string) bool {
	return thisRef.manages(tenantID) || (thisRef.role == pbxapi.RoleOperator && tenantID != "" && thisRef.tenantID == tenantID)
}

// record appends to the audit log; a failure to is logged by the caller's
// error, never lost silently.
func (thisRef *Service) record(ctx context.Context, p principal, tenantID, action, object, detail string) error {
	err := thisRef.store.AppendAudit(ctx, pbxapi.AuditEntry{Actor: p.actor(), TenantID: tenantID, Action: action, Object: object, Detail: detail})
	if err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	return nil
}

// changed tells every client that may read it of change.
func (thisRef *Service) changed(ctx context.Context, change pbxapi.Change) {
	if thisRef.clients == nil {
		return
	}
	for _, client := range thisRef.clients.Clients() {
		if !client.Takes(pbxapi.ChangedEvent) {
			continue
		}
		p, err := thisRef.principalOf(ctx, client.Identity())
		if err != nil {
			continue
		}
		if p.sees(change.TenantID) || (change.Kind == "user" && change.ID == p.user.ID) ||
			(change.Kind == "object" && p.role == pbxapi.RoleUser && change.TenantID == p.tenantID) ||
			(change.Kind == "tenant" && change.ID == p.tenantID) {
			client.Publish(pbxapi.ChangedEvent, change)
		}
	}
}

// closeEnded closes the connections whose session no longer opens: after
// sign-outs, password changes, users or tenants disabled or deleted.
func (thisRef *Service) closeEnded(ctx context.Context) {
	if thisRef.clients == nil {
		return
	}
	for _, client := range thisRef.clients.Clients() {
		if !strings.HasPrefix(client.Identity(), sessionPrefix) {
			continue
		}
		if _, err := thisRef.principalOf(ctx, client.Identity()); errors.Is(err, pbxapi.ErrNotSignedIn) {
			client.Close()
		}
	}
}

// Validation.

var (
	slugPattern     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	usernamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`)
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", pbxapi.ErrInvalid, fmt.Sprintf(format, args...))
}

func checkName(what, name string) error {
	if strings.TrimSpace(name) == "" || len(name) > 200 {
		return invalid("%s has 1 to 200 characters", what)
	}
	return nil
}

func checkEmail(email string) error {
	if email != "" && (len(email) > 254 || !strings.Contains(email, "@") || strings.ContainsAny(email, " \t\r\n<>")) {
		return invalid("e-mail %q", email)
	}
	return nil
}

// checkRole says whether role fits a user of tenantID: providers have no
// tenant, everyone else has one.
func checkRole(tenantID, role string) error {
	switch role {
	case pbxapi.RoleProvider:
		if tenantID != "" {
			return invalid("a provider belongs to no tenant")
		}
	case pbxapi.RoleAdmin, pbxapi.RoleOperator, pbxapi.RoleUser:
		if tenantID == "" {
			return invalid("an %s belongs to a tenant", role)
		}
	default:
		return invalid("role %q: provider, admin, operator or user", role)
	}
	return nil
}
