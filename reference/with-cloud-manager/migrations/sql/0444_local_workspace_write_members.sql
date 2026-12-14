SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_workspace_catalogs
    ADD COLUMN managed_scopes jsonb NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(managed_scopes)='object');
