package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
)

func open(t *testing.T) *Store {
	t.Helper()
	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "pbx.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestReopenKeepsSchemaAndData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pbx.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateTenant(ctx, pbxapi.Tenant{Slug: "acme", Name: "Acme"}); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.TenantBySlug(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
}

func TestTenantsAndUsers(t *testing.T) {
	ctx := context.Background()
	store := open(t)
	acme, err := store.CreateTenant(ctx, pbxapi.Tenant{Slug: "acme", Name: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateTenant(ctx, pbxapi.Tenant{Slug: "acme", Name: "Other"}); !errors.Is(err, pbxapi.ErrExists) {
		t.Fatalf("second acme: %v", err)
	}
	alice, err := store.CreateUser(ctx, pbxapi.User{TenantID: acme.ID, Username: "alice", Role: pbxapi.RoleAdmin}, "h1")
	if err != nil {
		t.Fatal(err)
	}
	// the same username in another tenant, and as a provider, is someone else
	if _, err := store.CreateUser(ctx, pbxapi.User{Username: "alice", Role: pbxapi.RoleProvider}, "h2"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateUser(ctx, pbxapi.User{TenantID: acme.ID, Username: "alice", Role: pbxapi.RoleUser}, "h3"); !errors.Is(err, pbxapi.ErrExists) {
		t.Fatalf("second acme alice: %v", err)
	}
	if _, err := store.CreateUser(ctx, pbxapi.User{Username: "alice", Role: pbxapi.RoleProvider}, "h4"); !errors.Is(err, pbxapi.ErrExists) {
		t.Fatalf("second provider alice: %v", err)
	}
	if _, err := store.CreateUser(ctx, pbxapi.User{TenantID: "nope", Username: "bob", Role: pbxapi.RoleUser}, "h"); !errors.Is(err, pbxapi.ErrNotFound) {
		t.Fatalf("user of a missing tenant: %v", err)
	}
	user, hash, err := store.Login(ctx, acme.ID, "alice")
	if err != nil || user.ID != alice.ID || hash != "h1" {
		t.Fatalf("Login = %+v %q %v", user, hash, err)
	}
	user, hash, err = store.Login(ctx, "", "alice")
	if err != nil || user.Role != pbxapi.RoleProvider || hash != "h2" {
		t.Fatalf("provider Login = %+v %q %v", user, hash, err)
	}
	alice.DisplayName, alice.Disabled = "Alice A.", true
	updated, err := store.UpdateUser(ctx, alice)
	if err != nil || updated.DisplayName != "Alice A." || !updated.Disabled || updated.Username != "alice" {
		t.Fatalf("UpdateUser = %+v %v", updated, err)
	}
	if users, _ := store.Users(ctx, acme.ID); len(users) != 1 {
		t.Fatalf("acme users %+v", users)
	}
	tenants, users, _ := store.Counts(ctx)
	if tenants != 1 || users != 2 {
		t.Fatalf("Counts = %d, %d", tenants, users)
	}
	// deleting the tenant takes its users and their sessions
	if _, err := store.CreateSession(ctx, Session{Digest: "d", UserID: alice.ID, Created: time.Now(), Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteTenant(ctx, acme.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.User(ctx, alice.ID); !errors.Is(err, pbxapi.ErrNotFound) {
		t.Fatalf("alice after her tenant went: %v", err)
	}
	if _, err := store.SessionByDigest(ctx, "d"); !errors.Is(err, pbxapi.ErrNotFound) {
		t.Fatalf("session after its user went: %v", err)
	}
	if err := store.DeleteTenant(ctx, acme.ID); !errors.Is(err, pbxapi.ErrNotFound) {
		t.Fatalf("deleting twice: %v", err)
	}
}

func TestSessionsExpire(t *testing.T) {
	ctx := context.Background()
	store := open(t)
	user, _ := store.CreateUser(ctx, pbxapi.User{Username: "root", Role: pbxapi.RoleProvider}, "h")
	now := time.Now()
	old, _ := store.CreateSession(ctx, Session{Digest: "old", UserID: user.ID, Created: now.Add(-2 * time.Hour), Expires: now.Add(-time.Hour)})
	live, _ := store.CreateSession(ctx, Session{Digest: "live", UserID: user.ID, Created: now, Expires: now.Add(time.Hour)})
	if n, err := store.DeleteExpiredSessions(ctx, now); err != nil || n != 1 {
		t.Fatalf("DeleteExpiredSessions = %d, %v", n, err)
	}
	if _, err := store.SessionByID(ctx, old.ID); !errors.Is(err, pbxapi.ErrNotFound) {
		t.Fatal("expired session kept")
	}
	if got, err := store.SessionByDigest(ctx, "live"); err != nil || got.ID != live.ID {
		t.Fatalf("live session: %+v %v", got, err)
	}
}

func TestAuditPagesAndTenants(t *testing.T) {
	ctx := context.Background()
	store := open(t)
	for i := 0; i < 5; i++ {
		tenant := "a"
		if i%2 == 1 {
			tenant = "b"
		}
		if err := store.AppendAudit(ctx, pbxapi.AuditEntry{Actor: "local", TenantID: tenant, Action: "x", Object: "o"}); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := store.Audit(ctx, pbxapi.AuditQuery{}, true)
	if len(all) != 5 || all[0].ID < all[4].ID {
		t.Fatalf("all: %+v", all)
	}
	a, _ := store.Audit(ctx, pbxapi.AuditQuery{TenantID: "a"}, false)
	if len(a) != 3 {
		t.Fatalf("a: %+v", a)
	}
	page, _ := store.Audit(ctx, pbxapi.AuditQuery{Limit: 2, Before: all[1].ID}, true)
	if len(page) != 2 || page[0].ID != all[2].ID {
		t.Fatalf("page: %+v", page)
	}
	// a caller limited to tenants sees nothing without naming one
	none, _ := store.Audit(ctx, pbxapi.AuditQuery{}, false)
	if len(none) != 0 {
		t.Fatalf("none: %+v", none)
	}
}

func TestDatabaseIsItsOwnersOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pbx.db")
	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, name := range []string{path, path + "-wal"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s: mode %v, want 0600", filepath.Base(name), mode)
		}
	}
}
