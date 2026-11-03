package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/pbxapi"
	datasql "goframework.io/data-sql"
)

// A database made before assignments keeps its tenants' DIDs and MACs.
func TestAssignmentsMigrationKeepsWhatTenantsHold(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pbx.db")
	db, err := datasql.Open(ctx, "sqlite:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	migrations, err := datasql.ReadMigrations(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(ctx, migrations[:3]); err != nil {
		t.Fatal(err)
	}
	old := &Store{db: db}
	acme, err := old.CreateTenant(ctx, pbxapi.Tenant{Slug: "acme", Name: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO objects (id, tenant_id, kind, name, number, data, created, updated) VALUES ('main', '` + acme.ID + `', 'did', 'Main', '+12125550100', '{}', 1, 1)`,
		`INSERT INTO claims (scope, key, object_id) VALUES ('did', '+12125550100', 'main')`,
		`INSERT INTO objects (id, tenant_id, kind, name, data, created, updated) VALUES ('desk', '` + acme.ID + `', 'device', 'Desk', '{}', 1, 1)`,
		`INSERT INTO claims (scope, key, object_id) VALUES ('mac', '0004f2aabbcc', 'desk'), ('sip:` + acme.ID + `', 'desk', 'desk')`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assignments, err := store.Assignments(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(assignments) != 2 || assignments[0].Key != "+12125550100" || assignments[1].Key != "0004f2aabbcc" || assignments[1].TenantID != acme.ID {
		t.Fatalf("assignments %+v", assignments)
	}
}

func TestAssignedClaims(t *testing.T) {
	ctx := context.Background()
	store := open(t)
	acme, _ := store.CreateTenant(ctx, pbxapi.Tenant{Slug: "acme", Name: "Acme"})
	globex, _ := store.CreateTenant(ctx, pbxapi.Tenant{Slug: "globex", Name: "Globex"})
	trunk := func(tenantID string) pbxapi.Object {
		o := pbxapi.Object{TenantID: tenantID, Kind: pbxapi.KindTrunk, Name: "carrier", Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkIP, Host: "sip.example.com"}}
		model.Normalize(&o)
		o, err := store.PutObject(ctx, o, model.Claims(o), model.Refs(o))
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	acmeTrunk, globexTrunk := trunk(acme.ID), trunk(globex.ID)
	did := func(tenantID, trunkID, number string, assign bool) error {
		o := pbxapi.Object{TenantID: tenantID, Kind: pbxapi.KindDID, Name: number, Number: number, DID: &pbxapi.DID{TrunkID: trunkID}}
		model.Normalize(&o)
		_, err := store.PutObjects(ctx, []Put{{Object: o, Claims: model.Claims(o), Refs: model.Refs(o), Assign: assign}})
		return err
	}

	if err := did(acme.ID, acmeTrunk.ID, "+12125550100", false); !errors.Is(err, pbxapi.ErrForbidden) {
		t.Fatalf("an unassigned DID: %v", err)
	}
	if err := did(globex.ID, globexTrunk.ID, "+12125550100", true); err != nil {
		t.Fatalf("a provider's put: %v", err)
	}
	if err := did(acme.ID, acmeTrunk.ID, "+12125550100", true); !errors.Is(err, pbxapi.ErrForbidden) {
		t.Fatalf("globex's DID put for acme by a provider: %v", err)
	}
	if _, err := store.Assign(ctx, acme.ID, pbxapi.AssignDID, []string{"+12125550101", "+12125550100"}); !errors.Is(err, pbxapi.ErrExists) {
		t.Fatalf("assigning globex's DID to acme: %v", err)
	}
	if got, _ := store.Assignments(ctx, acme.ID); len(got) != 0 {
		t.Fatalf("a refused assignment left %+v", got)
	}
	added, err := store.Assign(ctx, acme.ID, pbxapi.AssignDID, []string{"+12125550101", "+12125550102"})
	if err != nil || len(added) != 2 {
		t.Fatalf("assigned %v, %v", added, err)
	}
	if added, _ := store.Assign(ctx, acme.ID, pbxapi.AssignDID, []string{"+12125550101"}); len(added) != 0 {
		t.Fatalf("assigning again added %v", added)
	}
	if err := did(acme.ID, acmeTrunk.ID, "+12125550101", false); err != nil {
		t.Fatalf("an assigned DID: %v", err)
	}
	if _, err := store.Unassign(ctx, pbxapi.AssignDID, []string{"+12125550102", "+12125550101"}); !errors.Is(err, pbxapi.ErrInUse) {
		t.Fatalf("unassigning a DID in use: %v", err)
	}
	removed, err := store.Unassign(ctx, pbxapi.AssignDID, []string{"+12125550102", "+12125550199"})
	if err != nil || len(removed) != 1 || removed["+12125550102"] != acme.ID {
		t.Fatalf("unassigned %v, %v", removed, err)
	}
	if err := store.DeleteTenant(ctx, globex.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.Assignments(ctx, ""); len(got) != 1 || got[0].Key != "+12125550101" {
		t.Fatalf("after globex went: %+v", got)
	}
}
