SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_schedules
    ADD COLUMN last_verified_success_at timestamptz,
    ADD COLUMN last_verified_success_revision bigint,
    ADD CONSTRAINT cmp_inventory_verified_success_pair CHECK (
        (last_verified_success_at IS NULL AND last_verified_success_revision IS NULL)
        OR (last_verified_success_at IS NOT NULL AND last_verified_success_revision IS NOT NULL
            AND last_verified_success_revision > 0)) NOT VALID;
