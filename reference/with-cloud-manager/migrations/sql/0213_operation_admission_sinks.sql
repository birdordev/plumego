SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_event_sinks ADD COLUMN include_admissions boolean NOT NULL DEFAULT false;
