package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/codemodify/comms-pbx/internal/model"
	"github.com/codemodify/comms-pbx/pbxapi"
	datasql "goframework.io/data-sql"
)

// takeAssigned checks that claim's key is assigned to o's tenant, or
// assigns it when no tenant has it and assign allows.
func takeAssigned(ctx context.Context, tx *datasql.Tx, o pbxapi.Object, claim model.Claim, assign bool, now time.Time) error {
	var tenantID string
	err := tx.QueryRowContext(ctx, "SELECT tenant_id FROM assignments WHERE scope = ? AND key = ?", claim.Scope, claim.Key).Scan(&tenantID)
	switch {
	case errors.Is(err, sql.ErrNoRows) && assign:
		_, err = tx.ExecContext(ctx, "INSERT INTO assignments (scope, key, tenant_id, created) VALUES (?, ?, ?, ?)", claim.Scope, claim.Key, o.TenantID, millis(now))
		return err
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return err
	case tenantID == o.TenantID:
		return nil
	}
	// unassigned and assigned elsewhere read the same: another tenant's
	// numbers are none of this one's business
	return fmt.Errorf("%w: %s %q: %s is not assigned to the tenant; a provider assigns it", pbxapi.ErrForbidden, o.Kind, o.Name, claim.What)
}

// Assignments are a tenant's assignments ("" for every tenant's), by kind
// and key.
func (thisRef *Store) Assignments(ctx context.Context, tenantID string) ([]pbxapi.Assignment, error) {
	query := "SELECT scope, key, tenant_id, created FROM assignments"
	var args []any
	if tenantID != "" {
		query += " WHERE tenant_id = ?"
		args = append(args, tenantID)
	}
	rows, err := thisRef.db.QueryContext(ctx, query+" ORDER BY scope, key", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	assignments := []pbxapi.Assignment{}
	for rows.Next() {
		var a pbxapi.Assignment
		var created int64
		if err := rows.Scan(&a.Kind, &a.Key, &a.TenantID, &created); err != nil {
			return nil, err
		}
		a.Created = fromMillis(created)
		assignments = append(assignments, a)
	}
	return assignments, rows.Err()
}

// Assign assigns keys of scope to tenantID, all or none: a key the tenant
// has already stays as it is; one another tenant has is ErrExists. It
// returns the keys newly assigned.
func (thisRef *Store) Assign(ctx context.Context, tenantID, scope string, keys []string) ([]string, error) {
	now := millis(time.Now())
	var added []string
	err := thisRef.tx(ctx, func(ctx context.Context, tx *datasql.Tx) error {
		added = nil
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM tenants WHERE id = ?", tenantID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("tenant %s: %w", tenantID, pbxapi.ErrNotFound)
		}
		for _, key := range keys {
			var holder string
			err := tx.QueryRowContext(ctx, "SELECT tenant_id FROM assignments WHERE scope = ? AND key = ?", scope, key).Scan(&holder)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				if _, err := tx.ExecContext(ctx, "INSERT INTO assignments (scope, key, tenant_id, created) VALUES (?, ?, ?, ?)", scope, key, tenantID, now); err != nil {
					return err
				}
				added = append(added, key)
			case err != nil:
				return err
			case holder != tenantID:
				return fmt.Errorf("%w: %s %s is another tenant's", pbxapi.ErrExists, scope, key)
			}
		}
		return nil
	})
	return added, err
}

// Unassign takes keys of scope back, all or none: ErrInUse while an object
// claims one. It returns the keys' tenants, by key (keys never assigned
// are left out).
func (thisRef *Store) Unassign(ctx context.Context, scope string, keys []string) (map[string]string, error) {
	var removed map[string]string
	err := thisRef.tx(ctx, func(ctx context.Context, tx *datasql.Tx) error {
		removed = map[string]string{}
		for _, key := range keys {
			var holder string
			err := tx.QueryRowContext(ctx, "SELECT tenant_id FROM assignments WHERE scope = ? AND key = ?", scope, key).Scan(&holder)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			} else if err != nil {
				return err
			}
			var kind, name string
			err = tx.QueryRowContext(ctx, "SELECT o.kind, o.name FROM claims c JOIN objects o ON o.id = c.object_id WHERE c.scope = ? AND c.key = ?", scope, key).Scan(&kind, &name)
			if err == nil {
				return fmt.Errorf("%w: %s %s is %s %q's", pbxapi.ErrInUse, scope, key, kind, name)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM assignments WHERE scope = ? AND key = ?", scope, key); err != nil {
				return err
			}
			removed[key] = holder
		}
		return nil
	})
	return removed, err
}
