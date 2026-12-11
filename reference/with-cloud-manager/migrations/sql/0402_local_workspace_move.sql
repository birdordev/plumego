SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_workspace_catalogs
    ADD COLUMN move_sources jsonb NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(move_sources)='object');
