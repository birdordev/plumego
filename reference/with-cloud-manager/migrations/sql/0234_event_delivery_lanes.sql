SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_event_outbox ADD COLUMN is_terminal_backfill boolean NOT NULL DEFAULT false;
