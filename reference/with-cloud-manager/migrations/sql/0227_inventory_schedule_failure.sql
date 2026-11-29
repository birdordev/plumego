SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_schedules
    ADD COLUMN last_failure_reason text,
    ADD COLUMN last_failure_at timestamptz;
