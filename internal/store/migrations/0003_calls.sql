CREATE TABLE calls (
	id           TEXT PRIMARY KEY,
	tenant_id    TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
	direction    TEXT NOT NULL,
	from_number  TEXT NOT NULL DEFAULT '',
	to_number    TEXT NOT NULL DEFAULT '',
	extension_id TEXT NOT NULL DEFAULT '',
	answered_by  TEXT NOT NULL DEFAULT '',
	started      INTEGER NOT NULL,
	answered     INTEGER NOT NULL DEFAULT 0,
	ended        INTEGER NOT NULL DEFAULT 0,
	end_how      TEXT NOT NULL DEFAULT '',
	end_detail   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX calls_tenant ON calls (tenant_id, started);
CREATE INDEX calls_extension ON calls (extension_id, started);
CREATE INDEX calls_answered_by ON calls (answered_by, started);
CREATE TABLE call_events (
	call_id   TEXT NOT NULL REFERENCES calls(id) ON DELETE CASCADE,
	seq       INTEGER NOT NULL,
	at        INTEGER NOT NULL,
	kind      TEXT NOT NULL,
	object_id TEXT NOT NULL DEFAULT '',
	name      TEXT NOT NULL DEFAULT '',
	detail    TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (call_id, seq)
);
