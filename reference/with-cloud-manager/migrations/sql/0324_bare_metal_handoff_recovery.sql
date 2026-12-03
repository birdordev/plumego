SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_bare_metal_reclaims ADD COLUMN requested_credential_revision bigint
    CHECK (requested_credential_revision > 0 AND requested_credential_revision <= credential_revision);
