package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/pbxapi"
	datasql "goframework.io/data-sql"
)

var objectID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

const objectColumns = "id, tenant_id, kind, name, number, disabled, data, created, updated"

func scanObject(row interface{ Scan(...any) error }) (pbxapi.Object, error) {
	var o, columns pbxapi.Object
	var data string
	var created, updated int64
	if err := row.Scan(&columns.ID, &columns.TenantID, &columns.Kind, &columns.Name, &columns.Number, &columns.Disabled, &data, &created, &updated); err != nil {
		return pbxapi.Object{}, translate(err)
	}
	if err := json.Unmarshal([]byte(data), &o); err != nil {
		return pbxapi.Object{}, fmt.Errorf("object %s: %w", columns.ID, err)
	}
	o.ID, o.TenantID, o.Kind, o.Name, o.Number, o.Disabled = columns.ID, columns.TenantID, columns.Kind, columns.Name, columns.Number, columns.Disabled
	o.Created, o.Updated = fromMillis(created), fromMillis(updated)
	return o, nil
}

func scanObjects(rows *sql.Rows, err error) ([]pbxapi.Object, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	objects := []pbxapi.Object{}
	for rows.Next() {
		o, err := scanObject(rows)
		if err != nil {
			return nil, err
		}
		objects = append(objects, o)
	}
	return objects, rows.Err()
}

// Objects lists a tenant's objects of kind ("" for all), by kind and name.
func (thisRef *Store) Objects(ctx context.Context, tenantID, kind string) ([]pbxapi.Object, error) {
	if kind == "" {
		return scanObjects(thisRef.db.QueryContext(ctx, "SELECT "+objectColumns+" FROM objects WHERE tenant_id = ? ORDER BY kind, name, id", tenantID))
	}
	return scanObjects(thisRef.db.QueryContext(ctx, "SELECT "+objectColumns+" FROM objects WHERE tenant_id = ? AND kind = ? ORDER BY name, id", tenantID, kind))
}

// Object is the object with id.
func (thisRef *Store) Object(ctx context.Context, id string) (pbxapi.Object, error) {
	return scanObject(thisRef.db.QueryRowContext(ctx, "SELECT "+objectColumns+" FROM objects WHERE id = ?", id))
}

// UsedBy are the objects pointing at id.
func (thisRef *Store) UsedBy(ctx context.Context, id string) ([]pbxapi.Object, error) {
	return scanObjects(thisRef.db.QueryContext(ctx, "SELECT "+prefixed("o.", objectColumns)+
		" FROM refs r JOIN objects o ON o.id = r.from_id WHERE r.to_id = ? AND r.from_id != ? ORDER BY o.kind, o.name", id, id))
}

func prefixed(prefix, columns string) string {
	parts := strings.Split(columns, ", ")
	for i := range parts {
		parts[i] = prefix + parts[i]
	}
	return strings.Join(parts, ", ")
}

// Put is an object to keep, with its claims and refs (model.Claims,
// model.Refs).
type Put struct {
	Object pbxapi.Object
	Claims []model.Claim
	Refs   []model.Ref
	// Assign assigns the object's tenant the assigned claims' keys no
	// tenant has (a provider's put); without it they must be assigned to
	// it already.
	Assign bool
}

// PutObject keeps one object: PutObjects of one.
func (thisRef *Store) PutObject(ctx context.Context, o pbxapi.Object, claims []model.Claim, refs []model.Ref) (pbxapi.Object, error) {
	kept, err := thisRef.PutObjects(ctx, []Put{{Object: o, Claims: claims, Refs: refs}})
	if err != nil {
		return pbxapi.Object{}, err
	}
	return kept[0], nil
}

// PutObjects creates or replaces objects, all or none, in one transaction:
// an object without an ID, or with one no object has, is created; one
// replaced keeps its tenant and kind. Every object pointed at must be in
// the same tenant, kept already or among puts (so objects may point at
// each other, and at themselves: an IVR repeating), and of a kind the ref
// allows; every claim must be free, and an assigned claim's key assigned
// to the object's tenant (or free, and then assigned, with Put.Assign).
func (thisRef *Store) PutObjects(ctx context.Context, puts []Put) ([]pbxapi.Object, error) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	kept := make([]pbxapi.Object, len(puts))
	expected := make([]time.Time, len(puts)) // the Updated each put read, for the conflict check
	for i, put := range puts {
		expected[i] = put.Object.Updated
		o := put.Object
		if o.ID == "" {
			o.ID = NewID()
		} else if !objectID.MatchString(o.ID) {
			return nil, fmt.Errorf("%w: an ID is 1 to 64 letters, digits, dashes and underscores", pbxapi.ErrInvalid)
		}
		o.Updated = now
		kept[i] = o
	}
	err := thisRef.tx(ctx, func(ctx context.Context, tx *datasql.Tx) error {
		for i := range kept {
			o := &kept[i]
			var tenantID, kind string
			var created int64
			err := tx.QueryRowContext(ctx, "SELECT tenant_id, kind, created FROM objects WHERE id = ?", o.ID).Scan(&tenantID, &kind, &created)
			creating := errors.Is(err, sql.ErrNoRows)
			if creating {
				o.Created = now
			} else {
				if err != nil {
					return err
				}
				if tenantID != o.TenantID {
					return fmt.Errorf("%s %q: %w", o.Kind, o.Name, pbxapi.ErrNotFound)
				}
				if kind != o.Kind {
					return fmt.Errorf("%w: %s %q stays the kind it was made (%s)", pbxapi.ErrInvalid, o.Kind, o.Name, kind)
				}
				if !expected[i].IsZero() {
					var updated int64
					if err := tx.QueryRowContext(ctx, "SELECT updated FROM objects WHERE id = ?", o.ID).Scan(&updated); err != nil {
						return err
					}
					if updated != millis(expected[i]) {
						return fmt.Errorf("%w: %s %q", pbxapi.ErrConflict, o.Kind, o.Name)
					}
				}
				o.Created = fromMillis(created)
			}
			data, err := json.Marshal(o)
			if err != nil {
				return err
			}
			if creating {
				_, err = tx.ExecContext(ctx, "INSERT INTO objects ("+objectColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
					o.ID, o.TenantID, o.Kind, o.Name, o.Number, o.Disabled, string(data), millis(o.Created), millis(o.Updated))
			} else {
				_, err = tx.ExecContext(ctx, "UPDATE objects SET name = ?, number = ?, disabled = ?, data = ?, updated = ? WHERE id = ?",
					o.Name, o.Number, o.Disabled, string(data), millis(o.Updated), o.ID)
			}
			if err != nil {
				return fmt.Errorf("%s %q: %w", o.Kind, o.Name, translate(err))
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM claims WHERE object_id = ?", o.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM refs WHERE from_id = ?", o.ID); err != nil {
				return err
			}
		}
		// claims once every object of the batch let go of its old ones
		for i, put := range puts {
			o := kept[i]
			for _, claim := range put.Claims {
				if claim.Assigned {
					if err := takeAssigned(ctx, tx, o, claim, put.Assign, now); err != nil {
						return err
					}
				}
				if _, err := tx.ExecContext(ctx, "INSERT INTO claims (scope, key, object_id) VALUES (?, ?, ?)", claim.Scope, claim.Key, o.ID); err != nil {
					if errors.Is(translate(err), pbxapi.ErrExists) {
						// the holder is named only within the tenant: another
						// tenant's objects are none of its business
						var holder, tenantID string
						tx.QueryRowContext(ctx, "SELECT o.kind || ' ' || quote(o.name), o.tenant_id FROM claims c JOIN objects o ON o.id = c.object_id WHERE c.scope = ? AND c.key = ?",
							claim.Scope, claim.Key).Scan(&holder, &tenantID)
						if tenantID != o.TenantID {
							return fmt.Errorf("%w: %s %q: %s is taken", pbxapi.ErrExists, o.Kind, o.Name, claim.What)
						}
						return fmt.Errorf("%w: %s %q: %s is %s's", pbxapi.ErrExists, o.Kind, o.Name, claim.What, holder)
					}
					return err
				}
			}
		}
		// refs once every object of the batch is there
		for i, put := range puts {
			o := kept[i]
			for _, ref := range put.Refs {
				var tenantID, kind string
				err := tx.QueryRowContext(ctx, "SELECT tenant_id, kind FROM objects WHERE id = ?", ref.ID).Scan(&tenantID, &kind)
				if errors.Is(err, sql.ErrNoRows) || (err == nil && tenantID != o.TenantID) {
					return fmt.Errorf("%w: %s %q: %s (%s) is not there", pbxapi.ErrInvalid, o.Kind, o.Name, ref.What, ref.ID)
				} else if err != nil {
					return err
				}
				if !slices.Contains(ref.Kinds, kind) {
					return fmt.Errorf("%w: %s %q: %s (%s) is %s, not %s", pbxapi.ErrInvalid, o.Kind, o.Name, ref.What, ref.ID, model.A(kind), model.A(strings.Join(ref.Kinds, " or ")))
				}
				if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO refs (from_id, to_id) VALUES (?, ?)", o.ID, ref.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return kept, nil
}

// DeleteObject removes an object nothing else points at.
func (thisRef *Store) DeleteObject(ctx context.Context, id string) error {
	return thisRef.tx(ctx, func(ctx context.Context, tx *datasql.Tx) error {
		var users int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM refs WHERE to_id = ? AND from_id != ?", id, id).Scan(&users); err != nil {
			return err
		}
		if users > 0 {
			return fmt.Errorf("%w: %d object(s) point at it", pbxapi.ErrInUse, users)
		}
		return affected(tx.ExecContext(ctx, "DELETE FROM objects WHERE id = ?", id))
	})
}
