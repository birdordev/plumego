SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_workspace_catalogs
    ADD COLUMN recycle_sources jsonb NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(recycle_sources)='object');
