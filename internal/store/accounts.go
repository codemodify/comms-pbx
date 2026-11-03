package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
)

// Tenants.

const tenantColumns = "id, slug, name, disabled, created"

func scanTenant(row interface{ Scan(...any) error }) (pbxapi.Tenant, error) {
	var tenant pbxapi.Tenant
	var created int64
	err := row.Scan(&tenant.ID, &tenant.Slug, &tenant.Name, &tenant.Disabled, &created)
	tenant.Created = fromMillis(created)
	return tenant, translate(err)
}

// Tenants lists every tenant by slug.
func (thisRef *Store) Tenants(ctx context.Context) ([]pbxapi.Tenant, error) {
	rows, err := thisRef.db.QueryContext(ctx, "SELECT "+tenantColumns+" FROM tenants ORDER BY slug")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tenants := []pbxapi.Tenant{}
	for rows.Next() {
		tenant, err := scanTenant(rows)
		if err != nil {
			return nil, err
		}
		tenants = append(tenants, tenant)
	}
	return tenants, rows.Err()
}

// Tenant is the tenant with id.
func (thisRef *Store) Tenant(ctx context.Context, id string) (pbxapi.Tenant, error) {
	return scanTenant(thisRef.db.QueryRowContext(ctx, "SELECT "+tenantColumns+" FROM tenants WHERE id = ?", id))
}

// TenantBySlug is the tenant with slug.
func (thisRef *Store) TenantBySlug(ctx context.Context, slug string) (pbxapi.Tenant, error) {
	return scanTenant(thisRef.db.QueryRowContext(ctx, "SELECT "+tenantColumns+" FROM tenants WHERE slug = ?", slug))
}

// CreateTenant adds tenant, giving it an ID and its creation time.
func (thisRef *Store) CreateTenant(ctx context.Context, tenant pbxapi.Tenant) (pbxapi.Tenant, error) {
	tenant.ID, tenant.Created = NewID(), time.Now().UTC().Truncate(time.Millisecond)
	_, err := thisRef.db.ExecContext(ctx, "INSERT INTO tenants ("+tenantColumns+") VALUES (?, ?, ?, ?, ?)",
		tenant.ID, tenant.Slug, tenant.Name, tenant.Disabled, millis(tenant.Created))
	return tenant, translate(err)
}

// UpdateTenant changes a tenant's name and whether it is disabled.
func (thisRef *Store) UpdateTenant(ctx context.Context, tenant pbxapi.Tenant) (pbxapi.Tenant, error) {
	err := affected(thisRef.db.ExecContext(ctx, "UPDATE tenants SET name = ?, disabled = ? WHERE id = ?", tenant.Name, tenant.Disabled, tenant.ID))
	if err != nil {
		return pbxapi.Tenant{}, err
	}
	return thisRef.Tenant(ctx, tenant.ID)
}

// DeleteTenant removes a tenant and, by the schema's cascades, everything
// it owns.
func (thisRef *Store) DeleteTenant(ctx context.Context, id string) error {
	return affected(thisRef.db.ExecContext(ctx, "DELETE FROM tenants WHERE id = ?", id))
}

// Users.

const userColumns = "id, COALESCE(tenant_id, ''), username, display_name, email, role, disabled, created"

func scanUser(row interface{ Scan(...any) error }, more ...any) (pbxapi.User, error) {
	var user pbxapi.User
	var created int64
	err := row.Scan(append([]any{&user.ID, &user.TenantID, &user.Username, &user.DisplayName, &user.Email, &user.Role, &user.Disabled, &created}, more...)...)
	user.Created = fromMillis(created)
	return user, translate(err)
}

// Users lists a tenant's users ("" for the providers) by username.
func (thisRef *Store) Users(ctx context.Context, tenantID string) ([]pbxapi.User, error) {
	rows, err := thisRef.db.QueryContext(ctx, "SELECT "+userColumns+" FROM users WHERE COALESCE(tenant_id, '') = ? ORDER BY username", tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []pbxapi.User{}
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	return users, rows.Err()
}

// User is the user with id.
func (thisRef *Store) User(ctx context.Context, id string) (pbxapi.User, error) {
	return scanUser(thisRef.db.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", id))
}

// Login finds a tenant's user ("" for a provider) by username, with their
// password's hash.
func (thisRef *Store) Login(ctx context.Context, tenantID, username string) (pbxapi.User, string, error) {
	var hash string
	user, err := scanUser(thisRef.db.QueryRowContext(ctx,
		"SELECT "+userColumns+", password FROM users WHERE COALESCE(tenant_id, '') = ? AND username = ?", tenantID, username), &hash)
	return user, hash, err
}

// CreateUser adds user with their password's hash, giving them an ID and
// their creation time.
func (thisRef *Store) CreateUser(ctx context.Context, user pbxapi.User, hash string) (pbxapi.User, error) {
	user.ID, user.Created = NewID(), time.Now().UTC().Truncate(time.Millisecond)
	_, err := thisRef.db.ExecContext(ctx,
		"INSERT INTO users (id, tenant_id, username, display_name, email, role, password, disabled, created) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		user.ID, nullable(user.TenantID), user.Username, user.DisplayName, user.Email, user.Role, hash, user.Disabled, millis(user.Created))
	return user, translate(err)
}

// UpdateUser changes a user's display name, e-mail, role and whether they
// are disabled.
func (thisRef *Store) UpdateUser(ctx context.Context, user pbxapi.User) (pbxapi.User, error) {
	err := affected(thisRef.db.ExecContext(ctx, "UPDATE users SET display_name = ?, email = ?, role = ?, disabled = ? WHERE id = ?",
		user.DisplayName, user.Email, user.Role, user.Disabled, user.ID))
	if err != nil {
		return pbxapi.User{}, err
	}
	return thisRef.User(ctx, user.ID)
}

// SetPassword replaces a user's password's hash.
func (thisRef *Store) SetPassword(ctx context.Context, userID, hash string) error {
	return affected(thisRef.db.ExecContext(ctx, "UPDATE users SET password = ? WHERE id = ?", hash, userID))
}

// DeleteUser removes a user and their sessions.
func (thisRef *Store) DeleteUser(ctx context.Context, id string) error {
	return affected(thisRef.db.ExecContext(ctx, "DELETE FROM users WHERE id = ?", id))
}

// Counts are how many tenants and users there are.
func (thisRef *Store) Counts(ctx context.Context) (tenants, users int, err error) {
	err = thisRef.db.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM tenants), (SELECT COUNT(*) FROM users)").Scan(&tenants, &users)
	return tenants, users, err
}

// Sessions.

// Session is a signed-in user's session, kept by its token's digest.
type Session struct {
	ID      string
	Digest  string
	UserID  string
	Client  string
	Created time.Time
	Expires time.Time
}

// CreateSession adds session, giving it an ID.
func (thisRef *Store) CreateSession(ctx context.Context, session Session) (Session, error) {
	session.ID = NewID()
	_, err := thisRef.db.ExecContext(ctx, "INSERT INTO sessions (id, digest, user_id, client, created, expires) VALUES (?, ?, ?, ?, ?, ?)",
		session.ID, session.Digest, session.UserID, session.Client, millis(session.Created), millis(session.Expires))
	return session, translate(err)
}

func (thisRef *Store) session(ctx context.Context, column, value string) (Session, error) {
	var session Session
	var created, expires int64
	err := thisRef.db.QueryRowContext(ctx, "SELECT id, digest, user_id, client, created, expires FROM sessions WHERE "+column+" = ?", value).
		Scan(&session.ID, &session.Digest, &session.UserID, &session.Client, &created, &expires)
	session.Created, session.Expires = fromMillis(created), fromMillis(expires)
	return session, translate(err)
}

// SessionByDigest is the session whose token has digest.
func (thisRef *Store) SessionByDigest(ctx context.Context, digest string) (Session, error) {
	return thisRef.session(ctx, "digest", digest)
}

// SessionByID is the session with id.
func (thisRef *Store) SessionByID(ctx context.Context, id string) (Session, error) {
	return thisRef.session(ctx, "id", id)
}

// DeleteSession ends a session.
func (thisRef *Store) DeleteSession(ctx context.Context, id string) error {
	return affected(thisRef.db.ExecContext(ctx, "DELETE FROM sessions WHERE id = ?", id))
}

// DeleteUserSessions ends every session of a user but except's ("" for
// none).
func (thisRef *Store) DeleteUserSessions(ctx context.Context, userID, except string) error {
	_, err := thisRef.db.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ? AND id != ?", userID, except)
	return err
}

// DeleteExpiredSessions forgets the sessions that ended before now.
func (thisRef *Store) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	result, err := thisRef.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires < ?", millis(now))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// Audit.

// AppendAudit records a change.
func (thisRef *Store) AppendAudit(ctx context.Context, entry pbxapi.AuditEntry) error {
	if entry.At.IsZero() {
		entry.At = time.Now()
	}
	_, err := thisRef.db.ExecContext(ctx, "INSERT INTO audit (at, actor, tenant_id, action, object, detail) VALUES (?, ?, ?, ?, ?, ?)",
		millis(entry.At), entry.Actor, nullable(entry.TenantID), entry.Action, entry.Object, entry.Detail)
	return err
}

// Audit lists entries newest first. allTenants lists every tenant's and the
// install's own; otherwise only query.TenantID's.
func (thisRef *Store) Audit(ctx context.Context, query pbxapi.AuditQuery, allTenants bool) ([]pbxapi.AuditEntry, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 1000)
	before := query.Before
	if before <= 0 {
		before = 1<<63 - 1
	}
	var rows *sql.Rows
	var err error
	const columns = "SELECT id, at, actor, COALESCE(tenant_id, ''), action, object, detail FROM audit WHERE id < ?"
	if allTenants && query.TenantID == "" {
		rows, err = thisRef.db.QueryContext(ctx, columns+" ORDER BY id DESC LIMIT ?", before, limit)
	} else {
		rows, err = thisRef.db.QueryContext(ctx, columns+" AND tenant_id = ? ORDER BY id DESC LIMIT ?", before, query.TenantID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []pbxapi.AuditEntry{}
	for rows.Next() {
		var entry pbxapi.AuditEntry
		var at int64
		if err := rows.Scan(&entry.ID, &at, &entry.Actor, &entry.TenantID, &entry.Action, &entry.Object, &entry.Detail); err != nil {
			return nil, err
		}
		entry.At = fromMillis(at)
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
