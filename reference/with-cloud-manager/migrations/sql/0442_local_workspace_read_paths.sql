SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_workspace_catalogs
    ADD COLUMN read_scopes jsonb NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(read_scopes)='object');

ALTER TABLE cmp_local_workspace_reads
    ADD COLUMN read_scope jsonb
    CHECK (read_scope IS NULL OR jsonb_typeof(read_scope)='object');
