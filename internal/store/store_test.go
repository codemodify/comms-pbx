package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/model"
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

func TestObjects(t *testing.T) {
	ctx := context.Background()
	store := open(t)
	acme, _ := store.CreateTenant(ctx, pbxapi.Tenant{Slug: "acme", Name: "Acme"})
	globex, _ := store.CreateTenant(ctx, pbxapi.Tenant{Slug: "globex", Name: "Globex"})
	put := func(o pbxapi.Object) (pbxapi.Object, error) {
		if err := model.Normalize(&o); err != nil {
			return o, err
		}
		return store.PutObject(ctx, o, model.Claims(o), model.Refs(o))
	}
	vm, err := put(pbxapi.Object{TenantID: acme.ID, Kind: pbxapi.KindVoicemail, Name: "Alice", Voicemail: &pbxapi.Voicemail{}})
	if err != nil {
		t.Fatal(err)
	}
	alice, err := put(pbxapi.Object{TenantID: acme.ID, Kind: pbxapi.KindExtension, Name: "Alice", Number: "201", Extension: &pbxapi.Extension{VoicemailID: vm.ID}})
	if err != nil {
		t.Fatal(err)
	}
	// the number is acme's to give once; globex has its own 201
	_, err = put(pbxapi.Object{TenantID: acme.ID, Kind: pbxapi.KindExtension, Name: "Other", Number: "201", Extension: &pbxapi.Extension{}})
	if !errors.Is(err, pbxapi.ErrExists) || !strings.Contains(err.Error(), `number 201 is extension 'Alice'`) {
		t.Fatalf("a second acme 201: %v", err)
	}
	if _, err := put(pbxapi.Object{TenantID: globex.ID, Kind: pbxapi.KindExtension, Name: "Gina", Number: "201", Extension: &pbxapi.Extension{}}); err != nil {
		t.Fatalf("globex's 201: %v", err)
	}
	// references stay in the tenant and the kind
	_, err = put(pbxapi.Object{TenantID: globex.ID, Kind: pbxapi.KindExtension, Name: "Thief", Number: "202", Extension: &pbxapi.Extension{VoicemailID: vm.ID}})
	if !errors.Is(err, pbxapi.ErrInvalid) || !strings.Contains(err.Error(), "is not there") {
		t.Fatalf("another tenant's voicemail: %v", err)
	}
	_, err = put(pbxapi.Object{TenantID: acme.ID, Kind: pbxapi.KindExtension, Name: "Odd", Number: "203", Extension: &pbxapi.Extension{VoicemailID: alice.ID}})
	if !errors.Is(err, pbxapi.ErrInvalid) || !strings.Contains(err.Error(), "is an extension, not a voicemail") {
		t.Fatalf("an extension as voicemail: %v", err)
	}
	// in use, it stays; renumbered, its number frees
	if err := store.DeleteObject(ctx, vm.ID); !errors.Is(err, pbxapi.ErrInUse) {
		t.Fatalf("deleting a voicemail in use: %v", err)
	}
	if users, _ := store.UsedBy(ctx, vm.ID); len(users) != 1 || users[0].ID != alice.ID {
		t.Fatalf("UsedBy %+v", users)
	}
	alice.Number, alice.Extension.VoicemailID = "211", ""
	alice, err = put(alice)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := put(pbxapi.Object{TenantID: acme.ID, Kind: pbxapi.KindExtension, Name: "New", Number: "201", Extension: &pbxapi.Extension{}}); err != nil {
		t.Fatalf("201 after alice left it: %v", err)
	}
	if err := store.DeleteObject(ctx, vm.ID); err != nil {
		t.Fatalf("deleting a voicemail no longer used: %v", err)
	}
	got, err := store.Object(ctx, alice.ID)
	if err != nil || got.Number != "211" || got.Extension == nil || got.Extension.RingSeconds != 25 || got.Created.IsZero() || !got.Updated.After(got.Created.Add(-time.Second)) {
		t.Fatalf("alice read back: %+v %v", got, err)
	}
	// a kind stays
	alice.Kind, alice.Extension, alice.Voicemail = pbxapi.KindVoicemail, nil, &pbxapi.Voicemail{}
	alice.Number = ""
	if _, err := put(alice); !errors.Is(err, pbxapi.ErrInvalid) {
		t.Fatalf("an extension turned voicemail: %v", err)
	}
	// a tenant's deletion takes its objects, references among them included
	if err := store.DeleteTenant(ctx, acme.ID); err != nil {
		t.Fatal(err)
	}
	if objects, _ := store.Objects(ctx, acme.ID, ""); len(objects) != 0 {
		t.Fatalf("acme's objects outlived it: %+v", objects)
	}
}

func TestPutsOfAStaleObjectConflict(t *testing.T) {
	ctx := context.Background()
	store := open(t)
	acme, _ := store.CreateTenant(ctx, pbxapi.Tenant{Slug: "acme", Name: "Acme"})
	o := pbxapi.Object{TenantID: acme.ID, Kind: pbxapi.KindVoicemail, Name: "Box", Voicemail: &pbxapi.Voicemail{}}
	first, err := store.PutObject(ctx, o, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond) // updated is kept to the millisecond
	one, two := first, first
	one.Name, two.Name = "One", "Two"
	if _, err := store.PutObject(ctx, one, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutObject(ctx, two, nil, nil); !errors.Is(err, pbxapi.ErrConflict) {
		t.Fatalf("a put of what was read before another's change: %v", err)
	}
	two.Updated = time.Time{} // an import names no version
	if _, err := store.PutObject(ctx, two, nil, nil); err != nil {
		t.Fatal(err)
	}
}
