SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_event_sinks
    ADD COLUMN alert_chat_channel text CHECK (alert_chat_channel IN ('wecom'));

ALTER TABLE cmp_project_alert_delivery_retries
    DROP CONSTRAINT cmp_project_alert_delivery_retries_channel_check,
    ADD CONSTRAINT cmp_project_alert_delivery_retries_channel_check
        CHECK (channel IN ('webhook','smtp','wecom')) NOT VALID;
