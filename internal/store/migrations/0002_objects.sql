CREATE TABLE objects (
	id        TEXT PRIMARY KEY,
	tenant_id TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
	kind      TEXT NOT NULL,
	name      TEXT NOT NULL,
	number    TEXT NOT NULL DEFAULT '',
	disabled  INTEGER NOT NULL DEFAULT 0,
	data      TEXT NOT NULL,
	created   INTEGER NOT NULL,
	updated   INTEGER NOT NULL
);
CREATE INDEX objects_tenant ON objects (tenant_id, kind, name);
CREATE TABLE claims (
	scope     TEXT NOT NULL,
	key       TEXT NOT NULL,
	object_id TEXT NOT NULL REFERENCES objects(id) ON DELETE CASCADE,
	PRIMARY KEY (scope, key)
);
CREATE INDEX claims_object ON claims (object_id);
CREATE TABLE refs (
	from_id TEXT NOT NULL REFERENCES objects(id) ON DELETE CASCADE,
	to_id   TEXT NOT NULL REFERENCES objects(id),
	PRIMARY KEY (from_id, to_id)
);
CREATE INDEX refs_to ON refs (to_id);
