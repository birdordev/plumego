SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_workspace_catalogs
    ADD COLUMN write_actions jsonb NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(write_actions)='object'),
    ADD COLUMN policy_write_keys jsonb NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(policy_write_keys)='object');
