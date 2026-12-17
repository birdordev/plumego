SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_diagnostic_events
    DROP CONSTRAINT cmp_local_diagnostic_events_source_check,
    ADD CONSTRAINT cmp_local_diagnostic_events_source_check
        CHECK (source IN ('connector','host','fleet','website','protection','archive')) NOT VALID;

ALTER TABLE cmp_local_diagnostic_events VALIDATE CONSTRAINT cmp_local_diagnostic_events_source_check;
