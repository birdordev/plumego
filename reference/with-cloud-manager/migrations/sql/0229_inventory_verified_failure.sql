SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_schedules
    ADD COLUMN last_verified_failure_at timestamptz,
    ADD COLUMN last_verified_failure_revision bigint,
    ADD CONSTRAINT cmp_inventory_verified_failure_pair CHECK (
        (last_verified_failure_at IS NULL AND last_verified_failure_revision IS NULL)
        OR (last_verified_failure_at IS NOT NULL AND last_verified_failure_revision IS NOT NULL
            AND last_verified_failure_revision > 0)) NOT VALID;
