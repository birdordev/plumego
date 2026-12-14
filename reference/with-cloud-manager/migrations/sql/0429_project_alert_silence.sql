SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_project_alerts ADD COLUMN notification_silenced_until timestamptz;
