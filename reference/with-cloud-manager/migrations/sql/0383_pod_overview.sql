SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_pod_monitor_scopes
    ADD COLUMN state_counts integer[],
    ADD COLUMN usage_summary jsonb,
    ADD COLUMN usage_summary_until timestamptz;
