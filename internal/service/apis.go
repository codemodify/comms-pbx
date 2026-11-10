package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/codemodify/comms-pbx/internal/auth"
	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/internal/store"
	"github.com/codemodify/comms-pbx/pbxapi"
	"goframework.io/app-spec/kit/clienthost"
)

// Session.

type authAPI struct{ *Service }

func (thisRef authAPI) SignIn(ctx context.Context, in pbxapi.SignInInput) (pbxapi.SignedIn, error) {
	username, slug, _ := strings.Cut(strings.ToLower(strings.TrimSpace(in.Login)), "@")
	address := ""
	if client := clienthost.ClientOf(ctx); client != nil {
		address = client.Address()
		if host, _, err := net.SplitHostPort(address); err == nil {
			address = host
		}
	}
	keys := []string{"login:" + username + "@" + slug, "address:" + address}
	// R47: through pbx-wui every browser comes from pbx-wui's address, on
	// the loopback interface, until clienthost takes the browser's address
	// from a proxy it trusts: one key for them all would let ten wrong
	// passwords lock every browser out, so they count by login only
	if ip, err := netip.ParseAddr(address); err == nil && ip.IsLoopback() {
		keys = keys[:1]
	}
	// the attempt counts as a failure from the start, so that attempts made
	// at once cannot all pass before any failed
	if !thisRef.throttle.begin(keys, thisRef.now()) {
		return pbxapi.SignedIn{}, pbxapi.ErrTooManyTries
	}
	fail := func() (pbxapi.SignedIn, error) { return pbxapi.SignedIn{}, pbxapi.ErrBadCredentials }
	tenantID := ""
	var tenant pbxapi.Tenant
	if slug != "" {
		var err error
		if tenant, err = thisRef.store.TenantBySlug(ctx, slug); err != nil || tenant.Disabled {
			auth.Waste(ctx, in.Password)
			return fail()
		}
		tenantID = tenant.ID
	}
	user, hash, err := thisRef.store.Login(ctx, tenantID, username)
	if err != nil {
		auth.Waste(ctx, in.Password)
		return fail()
	}
	ok, rehash := auth.Verify(ctx, in.Password, hash)
	if !ok || user.Disabled {
		return fail()
	}
	thisRef.throttle.succeeded(keys)
	if rehash {
		if hash, err := auth.Hash(ctx, in.Password); err == nil {
			thisRef.store.SetPassword(ctx, user.ID, hash)
		}
	}
	token, digest := auth.NewToken()
	now := thisRef.now().UTC()
	client := in.Client
	if len(client) > 200 {
		client = client[:200]
	}
	session, err := thisRef.store.CreateSession(ctx, store.Session{Digest: digest, UserID: user.ID, Client: client, Created: now, Expires: now.Add(SessionLifetime)})
	if err != nil {
		return pbxapi.SignedIn{}, err
	}
	p := principal{role: user.Role, tenantID: tenantID, tenant: tenant, user: user, sessionID: session.ID}
	if err := thisRef.record(ctx, p, tenantID, "session.signin", "user/"+user.ID, client); err != nil {
		return pbxapi.SignedIn{}, err
	}
	return pbxapi.SignedIn{Token: token, Expires: session.Expires, User: user}, nil
}

func (thisRef authAPI) SignOut(ctx context.Context) error {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return err
	}
	if p.sessionID == "" {
		return nil // the local administrator has no session
	}
	if err := thisRef.store.DeleteSession(ctx, p.sessionID); err != nil && !errors.Is(err, pbxapi.ErrNotFound) {
		return err
	}
	if err := thisRef.record(ctx, p, p.tenantID, "session.signout", "user/"+p.user.ID, ""); err != nil {
		return err
	}
	go thisRef.closeEnded(context.WithoutCancel(ctx))
	return nil
}

func (thisRef authAPI) Me(ctx context.Context) (pbxapi.Me, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return pbxapi.Me{}, err
	}
	me := pbxapi.Me{Local: p.local, Role: p.role}
	if !p.local {
		user := p.user
		me.User = &user
	}
	if p.tenantID != "" {
		tenant := p.tenant
		me.Tenant = &tenant
	}
	return me, nil
}

func (thisRef authAPI) ChangePassword(ctx context.Context, in pbxapi.ChangePasswordInput) error {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return err
	}
	if p.local {
		return fmt.Errorf("%w: the local administrator has no password", pbxapi.ErrInvalid)
	}
	keys := []string{"password:" + p.user.ID}
	if !thisRef.throttle.begin(keys, thisRef.now()) {
		return pbxapi.ErrTooManyTries
	}
	_, hash, err := thisRef.store.Login(ctx, p.tenantID, p.user.Username)
	if err != nil {
		return err
	}
	if ok, _ := auth.Verify(ctx, in.Old, hash); !ok {
		return pbxapi.ErrBadCredentials
	}
	thisRef.throttle.succeeded(keys)
	if err := auth.CheckPassword(in.New); err != nil {
		return fmt.Errorf("%w: %v", pbxapi.ErrInvalid, err)
	}
	if hash, err = auth.Hash(ctx, in.New); err != nil {
		return err
	}
	if err := thisRef.store.SetPassword(ctx, p.user.ID, hash); err != nil {
		return err
	}
	// every other session of theirs ends; this one goes on
	if err := thisRef.endSessionsBut(ctx, p.user.ID, p.sessionID); err != nil {
		return err
	}
	return thisRef.record(ctx, p, p.tenantID, "user.password", "user/"+p.user.ID, "own")
}

// endSessionsBut ends a user's sessions except keep (none when "") and
// closes their connections.
func (thisRef *Service) endSessionsBut(ctx context.Context, userID, keep string) error {
	if err := thisRef.store.DeleteUserSessions(ctx, userID, keep); err != nil {
		return err
	}
	go thisRef.closeEnded(context.WithoutCancel(ctx))
	return nil
}

// System.

type systemAPI struct{ *Service }

func (thisRef systemAPI) Info(ctx context.Context) (pbxapi.SystemInfo, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return pbxapi.SystemInfo{}, err
	}
	if !p.provider() { // the install's size is the provider's to know
		return pbxapi.SystemInfo{Version: thisRef.version, API: pbxapi.Version, Started: thisRef.started}, nil
	}
	tenants, users, err := thisRef.store.Counts(ctx)
	if err != nil {
		return pbxapi.SystemInfo{}, err
	}
	clients := 0
	if thisRef.clients != nil {
		clients = len(thisRef.clients.Clients())
	}
	return pbxapi.SystemInfo{Version: thisRef.version, API: pbxapi.Version, Started: thisRef.started,
		Tenants: tenants, Users: users, Clients: clients}, nil
}

// Tenants.

type tenantsAPI struct{ *Service }

func (thisRef tenantsAPI) List(ctx context.Context) ([]pbxapi.Tenant, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if p.provider() {
		return thisRef.store.Tenants(ctx)
	}
	return []pbxapi.Tenant{p.tenant}, nil
}

func (thisRef tenantsAPI) Create(ctx context.Context, in pbxapi.TenantInput) (pbxapi.Tenant, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return pbxapi.Tenant{}, err
	}
	if !p.provider() {
		return pbxapi.Tenant{}, pbxapi.ErrForbidden
	}
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	if !slugPattern.MatchString(in.Slug) {
		return pbxapi.Tenant{}, invalid("slug %q: lowercase letters, digits and dashes, 1 to 63", in.Slug)
	}
	if err := checkName("a tenant's name", in.Name); err != nil {
		return pbxapi.Tenant{}, err
	}
	tenant, err := thisRef.store.CreateTenant(ctx, pbxapi.Tenant{Slug: in.Slug, Name: strings.TrimSpace(in.Name)})
	if err != nil {
		return pbxapi.Tenant{}, err
	}
	if err := thisRef.record(ctx, p, tenant.ID, "tenant.create", "tenant/"+tenant.ID, tenant.Slug); err != nil {
		return pbxapi.Tenant{}, err
	}
	thisRef.changed(ctx, pbxapi.Change{Kind: "tenant", ID: tenant.ID, TenantID: tenant.ID, Op: "created"})
	return tenant, nil
}

func (thisRef tenantsAPI) Update(ctx context.Context, in pbxapi.Tenant) (pbxapi.Tenant, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return pbxapi.Tenant{}, err
	}
	if !p.provider() {
		return pbxapi.Tenant{}, pbxapi.ErrForbidden
	}
	if err := checkName("a tenant's name", in.Name); err != nil {
		return pbxapi.Tenant{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	tenant, err := thisRef.store.UpdateTenant(ctx, in)
	if err != nil {
		return pbxapi.Tenant{}, err
	}
	if err := thisRef.record(ctx, p, tenant.ID, "tenant.update", "tenant/"+tenant.ID, fmt.Sprintf("name=%q disabled=%v", tenant.Name, tenant.Disabled)); err != nil {
		return pbxapi.Tenant{}, err
	}
	thisRef.changed(ctx, pbxapi.Change{Kind: "tenant", ID: tenant.ID, TenantID: tenant.ID, Op: "updated"})
	if err := thisRef.reloadDirectory(ctx, tenant.ID); err != nil {
		return pbxapi.Tenant{}, err
	}
	if tenant.Disabled {
		go thisRef.closeEnded(context.WithoutCancel(ctx))
	}
	return tenant, nil
}

func (thisRef tenantsAPI) Delete(ctx context.Context, id string) error {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return err
	}
	if !p.provider() {
		return pbxapi.ErrForbidden
	}
	tenant, err := thisRef.store.Tenant(ctx, id)
	if err != nil {
		return err
	}
	// the clients to tell are found before the tenant's users go
	thisRef.changed(ctx, pbxapi.Change{Kind: "tenant", ID: id, TenantID: id, Op: "deleted"})
	if err := thisRef.store.DeleteTenant(ctx, id); err != nil {
		return err
	}
	if err := thisRef.record(ctx, p, "", "tenant.delete", "tenant/"+id, tenant.Slug); err != nil {
		return err
	}
	if thisRef.telephony.Directory != nil {
		thisRef.telephony.Directory.Forget(id)
	}
	if thisRef.telephony.Location != nil {
		thisRef.telephony.Location.UnregisterTenant(id)
	}
	go thisRef.closeEnded(context.WithoutCancel(ctx))
	return nil
}

// Users.

type usersAPI struct{ *Service }

func (thisRef usersAPI) List(ctx context.Context, tenantID string) ([]pbxapi.User, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if !p.sees(tenantID) {
		return nil, pbxapi.ErrForbidden
	}
	return thisRef.store.Users(ctx, tenantID)
}

func (thisRef usersAPI) Create(ctx context.Context, in pbxapi.UserInput) (pbxapi.User, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return pbxapi.User{}, err
	}
	if !p.manages(in.TenantID) {
		return pbxapi.User{}, pbxapi.ErrForbidden
	}
	in.Username = strings.ToLower(strings.TrimSpace(in.Username))
	if !usernamePattern.MatchString(in.Username) {
		return pbxapi.User{}, invalid("username %q: lowercase letters, digits, dots, dashes and underscores, 1 to 64", in.Username)
	}
	if err := checkRole(in.TenantID, in.Role); err != nil {
		return pbxapi.User{}, err
	}
	if err := checkEmail(in.Email); err != nil {
		return pbxapi.User{}, err
	}
	if err := auth.CheckPassword(in.Password); err != nil {
		return pbxapi.User{}, fmt.Errorf("%w: %v", pbxapi.ErrInvalid, err)
	}
	hash, err := auth.Hash(ctx, in.Password)
	if err != nil {
		return pbxapi.User{}, err
	}
	user, err := thisRef.store.CreateUser(ctx, pbxapi.User{TenantID: in.TenantID, Username: in.Username,
		DisplayName: strings.TrimSpace(in.DisplayName), Email: strings.TrimSpace(in.Email), Role: in.Role}, hash)
	if err != nil {
		return pbxapi.User{}, err
	}
	if err := thisRef.record(ctx, p, user.TenantID, "user.create", "user/"+user.ID, user.Username+" "+user.Role); err != nil {
		return pbxapi.User{}, err
	}
	thisRef.changed(ctx, pbxapi.Change{Kind: "user", ID: user.ID, TenantID: user.TenantID, Op: "created"})
	return user, nil
}

// target is the user id, when p manages them.
func (thisRef usersAPI) target(ctx context.Context, p principal, id string) (pbxapi.User, error) {
	user, err := thisRef.store.User(ctx, id)
	if err != nil {
		return pbxapi.User{}, err
	}
	if !p.manages(user.TenantID) {
		if p.sees(user.TenantID) {
			return pbxapi.User{}, pbxapi.ErrForbidden
		}
		return pbxapi.User{}, pbxapi.ErrNotFound // other tenants' users are not even there
	}
	return user, nil
}

func (thisRef usersAPI) Update(ctx context.Context, in pbxapi.User) (pbxapi.User, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return pbxapi.User{}, err
	}
	user, err := thisRef.target(ctx, p, in.ID)
	if err != nil {
		return pbxapi.User{}, err
	}
	if err := checkRole(user.TenantID, in.Role); err != nil {
		return pbxapi.User{}, err
	}
	if err := checkEmail(in.Email); err != nil {
		return pbxapi.User{}, err
	}
	if user.ID == p.user.ID && (in.Role != user.Role || in.Disabled) {
		return pbxapi.User{}, invalid("you cannot change your own role or disable yourself")
	}
	user.DisplayName, user.Email, user.Role, user.Disabled = strings.TrimSpace(in.DisplayName), strings.TrimSpace(in.Email), in.Role, in.Disabled
	user, err = thisRef.store.UpdateUser(ctx, user)
	if err != nil {
		return pbxapi.User{}, err
	}
	if err := thisRef.record(ctx, p, user.TenantID, "user.update", "user/"+user.ID, fmt.Sprintf("role=%s disabled=%v", user.Role, user.Disabled)); err != nil {
		return pbxapi.User{}, err
	}
	thisRef.changed(ctx, pbxapi.Change{Kind: "user", ID: user.ID, TenantID: user.TenantID, Op: "updated"})
	if user.Disabled {
		go thisRef.closeEnded(context.WithoutCancel(ctx))
	}
	return user, nil
}

func (thisRef usersAPI) SetPassword(ctx context.Context, in pbxapi.PasswordInput) error {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return err
	}
	user, err := thisRef.target(ctx, p, in.UserID)
	if err != nil {
		return err
	}
	if err := auth.CheckPassword(in.Password); err != nil {
		return fmt.Errorf("%w: %v", pbxapi.ErrInvalid, err)
	}
	hash, err := auth.Hash(ctx, in.Password)
	if err != nil {
		return err
	}
	if err := thisRef.store.SetPassword(ctx, user.ID, hash); err != nil {
		return err
	}
	keep := ""
	if user.ID == p.user.ID {
		keep = p.sessionID
	}
	if err := thisRef.endSessionsBut(ctx, user.ID, keep); err != nil {
		return err
	}
	return thisRef.record(ctx, p, user.TenantID, "user.password", "user/"+user.ID, "set")
}

func (thisRef usersAPI) Delete(ctx context.Context, id string) error {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return err
	}
	user, err := thisRef.target(ctx, p, id)
	if err != nil {
		return err
	}
	if user.ID == p.user.ID {
		return invalid("you cannot delete yourself")
	}
	thisRef.changed(ctx, pbxapi.Change{Kind: "user", ID: user.ID, TenantID: user.TenantID, Op: "deleted"})
	if err := thisRef.store.DeleteUser(ctx, user.ID); err != nil {
		return err
	}
	if err := thisRef.record(ctx, p, user.TenantID, "user.delete", "user/"+user.ID, user.Username); err != nil {
		return err
	}
	go thisRef.closeEnded(context.WithoutCancel(ctx))
	return nil
}

// Audit.

type auditAPI struct{ *Service }

func (thisRef auditAPI) List(ctx context.Context, in pbxapi.AuditQuery) ([]pbxapi.AuditEntry, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if p.provider() {
		return thisRef.store.Audit(ctx, in, true)
	}
	if p.role != pbxapi.RoleAdmin {
		return nil, pbxapi.ErrForbidden
	}
	if in.TenantID != "" && in.TenantID != p.tenantID {
		return nil, pbxapi.ErrForbidden
	}
	in.TenantID = p.tenantID
	return thisRef.store.Audit(ctx, in, false)
}

// throttle refuses sign-ins from a login or an address after too many
// failures, for a while.
type throttle struct {
	mutex sync.Mutex
	keys  map[string]*failures
}

type failures struct {
	count int
	first time.Time
}

const (
	maxFailures    = 10
	failuresWindow = 15 * time.Minute
)

func newThrottle() *throttle { return &throttle{keys: map[string]*failures{}} }

// begin counts an attempt for keys, as a failure until it succeeds, and
// says whether it may go on: none of the keys at its limit.
func (thisRef *throttle) begin(keys []string, now time.Time) bool {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	for _, key := range keys {
		if f := thisRef.keys[key]; f != nil {
			if now.Sub(f.first) > failuresWindow {
				delete(thisRef.keys, key)
			} else if f.count >= maxFailures {
				return false
			}
		}
	}
	if len(thisRef.keys) > 100_000 { // a flood of addresses: start over rather than grow
		thisRef.keys = map[string]*failures{}
	}
	for _, key := range keys {
		if f := thisRef.keys[key]; f != nil {
			f.count++
		} else {
			thisRef.keys[key] = &failures{count: 1, first: now}
		}
	}
	return true
}

// succeeded forgets the first key's failures (the login's) and takes the
// attempt back from the others' (the address's).
func (thisRef *throttle) succeeded(keys []string) {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	delete(thisRef.keys, keys[0])
	for _, key := range keys[1:] {
		if f := thisRef.keys[key]; f != nil && f.count > 0 {
			f.count--
		}
	}
}

func (thisRef tenantsAPI) Assignments(ctx context.Context, tenantID string) ([]pbxapi.Assignment, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if tenantID == "" && !p.provider() {
		tenantID = p.tenantID
	}
	if tenantID != "" && !p.sees(tenantID) {
		return nil, pbxapi.ErrForbidden
	}
	return thisRef.store.Assignments(ctx, tenantID)
}

// assignKeys are in's keys, DID blocks expanded, normalized, without
// repeats.
func assignKeys(in pbxapi.AssignInput) ([]string, error) {
	if len(in.Keys) == 0 || len(in.Keys) > pbxapi.MaxAssign {
		return nil, invalid("1 to %d keys at once", pbxapi.MaxAssign)
	}
	given := in.Keys
	if in.Kind == pbxapi.AssignDID {
		var err error
		if given, err = model.ExpandDIDs(given, pbxapi.MaxAssign); err != nil {
			return nil, err
		}
	}
	keys := make([]string, 0, len(given))
	seen := map[string]bool{}
	for _, key := range given {
		key, err := model.NormalizeAssignment(in.Kind, key)
		if err != nil {
			return nil, err
		}
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// keysDetail names keys in the audit log: a block by its ends.
func keysDetail(kind string, keys []string) string {
	switch len(keys) {
	case 1:
		return kind + " " + keys[0]
	case 2:
		return kind + " " + keys[0] + ", " + keys[1]
	}
	return fmt.Sprintf("%s %s … %s (%d)", kind, keys[0], keys[len(keys)-1], len(keys))
}

func (thisRef tenantsAPI) Assign(ctx context.Context, in pbxapi.AssignInput) ([]pbxapi.Assignment, error) {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return nil, err
	}
	if !p.provider() {
		return nil, pbxapi.ErrForbidden
	}
	keys, err := assignKeys(in)
	if err != nil {
		return nil, err
	}
	added, err := thisRef.store.Assign(ctx, in.TenantID, in.Kind, keys)
	if err != nil {
		return nil, err
	}
	if len(added) > 0 {
		if err := thisRef.record(ctx, p, in.TenantID, "tenant.assign", "tenant/"+in.TenantID, keysDetail(in.Kind, added)); err != nil {
			return nil, err
		}
		thisRef.changed(ctx, pbxapi.Change{Kind: "tenant", ID: in.TenantID, TenantID: in.TenantID, Op: "updated"})
	}
	return thisRef.store.Assignments(ctx, in.TenantID)
}

func (thisRef tenantsAPI) Unassign(ctx context.Context, in pbxapi.AssignInput) error {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return err
	}
	if !p.provider() {
		return pbxapi.ErrForbidden
	}
	keys, err := assignKeys(in)
	if err != nil {
		return err
	}
	removed, err := thisRef.store.Unassign(ctx, in.Kind, keys)
	if err != nil {
		return err
	}
	byTenant := map[string][]string{}
	for _, key := range keys {
		if tenantID, ok := removed[key]; ok {
			byTenant[tenantID] = append(byTenant[tenantID], key)
		}
	}
	for tenantID, keys := range byTenant {
		if err := thisRef.record(ctx, p, tenantID, "tenant.unassign", "tenant/"+tenantID, keysDetail(in.Kind, keys)); err != nil {
			return err
		}
		thisRef.changed(ctx, pbxapi.Change{Kind: "tenant", ID: tenantID, TenantID: tenantID, Op: "updated"})
	}
	return nil
}
