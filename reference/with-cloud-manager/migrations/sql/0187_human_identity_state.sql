SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_principals
    ADD COLUMN human_state_revision bigint NOT NULL DEFAULT 1,
    ADD CONSTRAINT cmp_principals_human_state_revision_check CHECK (human_state_revision > 0) NOT VALID;

ALTER TABLE cmp_identity_install_records
    DROP CONSTRAINT cmp_identity_install_records_tenant_id_action_subject_id_key,
    DROP CONSTRAINT cmp_identity_install_records_action_check,
    ALTER COLUMN binding_hash DROP NOT NULL,
    ADD COLUMN state_revision bigint NOT NULL DEFAULT 0,
    ADD COLUMN active boolean;

ALTER TABLE cmp_identity_install_records
    ADD CONSTRAINT cmp_identity_install_records_state_check CHECK (
        (action IN ('bootstrap-project','register-human') AND binding_hash IS NOT NULL AND state_revision=0 AND active IS NULL)
        OR (action='set-human-state' AND binding_hash IS NULL AND state_revision>1 AND active IS NOT NULL)
    ) NOT VALID,
    ADD UNIQUE (tenant_id,action,subject_id,state_revision);
