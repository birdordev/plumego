SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_bare_metal_reclaims ADD COLUMN requested_ownership_revision bigint
    CHECK (requested_ownership_revision > 0 AND requested_ownership_revision <= ownership_revision);

DROP INDEX cmp_bare_metal_recovery_open;
CREATE UNIQUE INDEX cmp_bare_metal_recovery_open ON cmp_bare_metal_reclaim_recoveries (reclaim_id)
    WHERE state='requested';
