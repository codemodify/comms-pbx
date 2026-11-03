package store

import (
	"context"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
	datasql "goframework.io/data-sql"
)

// AddCall keeps a finished call and its events.
func (thisRef *Store) AddCall(ctx context.Context, c pbxapi.CallRecord) error {
	optional := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return millis(t)
	}
	return thisRef.tx(ctx, func(ctx context.Context, tx *datasql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO calls (id, tenant_id, direction, from_number, to_number, extension_id, answered_by,
			started, answered, ended, end_how, end_detail) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.ID, c.TenantID, c.Direction, c.From, c.To, c.ExtensionID, c.AnsweredBy, millis(c.Started), optional(c.Answered), optional(c.Ended), c.End, c.Detail)
		if err != nil {
			return translate(err)
		}
		for i, e := range c.Events {
			if _, err := tx.ExecContext(ctx, "INSERT INTO call_events (call_id, seq, at, kind, object_id, name, detail) VALUES (?, ?, ?, ?, ?, ?, ?)",
				c.ID, i, millis(e.At), e.Kind, e.ObjectID, e.Name, e.Detail); err != nil {
				return err
			}
		}
		return nil
	})
}

const callColumns = "id, tenant_id, direction, from_number, to_number, extension_id, answered_by, started, answered, ended, end_how, end_detail"

func scanCall(row interface{ Scan(...any) error }) (pbxapi.CallRecord, error) {
	var c pbxapi.CallRecord
	var started, answered, ended int64
	if err := row.Scan(&c.ID, &c.TenantID, &c.Direction, &c.From, &c.To, &c.ExtensionID, &c.AnsweredBy, &started, &answered, &ended, &c.End, &c.Detail); err != nil {
		return pbxapi.CallRecord{}, translate(err)
	}
	c.Started = fromMillis(started)
	if answered != 0 {
		c.Answered = fromMillis(answered)
	}
	if ended != 0 {
		c.Ended = fromMillis(ended)
	}
	return c, nil
}

// Calls lists a tenant's calls newest first; extensions, when given, keeps
// those placed or answered by one of them.
func (thisRef *Store) Calls(ctx context.Context, tenantID string, extensions []string, limit int, before time.Time) ([]pbxapi.CallRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 1000)
	until := int64(1<<63 - 1)
	if !before.IsZero() {
		until = millis(before)
	}
	query := "SELECT " + callColumns + " FROM calls WHERE tenant_id = ? AND started < ?"
	args := []any{tenantID, until}
	if extensions != nil {
		if len(extensions) == 0 {
			return []pbxapi.CallRecord{}, nil
		}
		query += " AND (extension_id IN (" + placeholders(len(extensions)) + ") OR answered_by IN (" + placeholders(len(extensions)) + "))"
		for range 2 {
			for _, id := range extensions {
				args = append(args, id)
			}
		}
	}
	rows, err := thisRef.db.QueryContext(ctx, query+" ORDER BY started DESC, id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	calls := []pbxapi.CallRecord{}
	for rows.Next() {
		c, err := scanCall(rows)
		if err != nil {
			return nil, err
		}
		calls = append(calls, c)
	}
	return calls, rows.Err()
}

func placeholders(n int) string {
	out := make([]byte, 0, 2*n)
	for i := range n {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, '?')
	}
	return string(out)
}

// Call is a call with its events.
func (thisRef *Store) Call(ctx context.Context, id string) (pbxapi.CallRecord, error) {
	c, err := scanCall(thisRef.db.QueryRowContext(ctx, "SELECT "+callColumns+" FROM calls WHERE id = ?", id))
	if err != nil {
		return c, err
	}
	rows, err := thisRef.db.QueryContext(ctx, "SELECT at, kind, object_id, name, detail FROM call_events WHERE call_id = ? ORDER BY seq", id)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var e pbxapi.CallEvent
		var at int64
		if err := rows.Scan(&at, &e.Kind, &e.ObjectID, &e.Name, &e.Detail); err != nil {
			return c, err
		}
		e.At = fromMillis(at)
		c.Events = append(c.Events, e)
	}
	return c, rows.Err()
}
