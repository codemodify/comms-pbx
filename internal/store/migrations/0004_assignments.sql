CREATE TABLE assignments (
	scope     TEXT NOT NULL,
	key       TEXT NOT NULL,
	tenant_id TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
	created   INTEGER NOT NULL,
	PRIMARY KEY (scope, key)
);
CREATE INDEX assignments_tenant ON assignments (tenant_id, scope, key);
-- what tenants hold already stays theirs
INSERT INTO assignments (scope, key, tenant_id, created)
	SELECT c.scope, c.key, o.tenant_id, o.created FROM claims c JOIN objects o ON o.id = c.object_id
	WHERE c.scope IN ('did', 'mac');
