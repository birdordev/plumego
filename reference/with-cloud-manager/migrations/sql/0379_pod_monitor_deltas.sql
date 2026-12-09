SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_pod_monitor_scopes ADD COLUMN last_delta bytea;
