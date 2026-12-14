SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_connectors
    ADD COLUMN registry_policy_revision bigint NOT NULL DEFAULT 0 CHECK (registry_policy_revision >= 0),
    ADD COLUMN paused_registries jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(paused_registries) = 'array');
