SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_event_sinks
    DROP CONSTRAINT cmp_operation_event_sinks_alert_chat_channel_check,
    ADD CONSTRAINT cmp_operation_event_sinks_alert_chat_channel_check
        CHECK (alert_chat_channel IN ('wecom','feishu','dingtalk')) NOT VALID;

ALTER TABLE cmp_project_alert_delivery_retries
    DROP CONSTRAINT cmp_project_alert_delivery_retries_channel_check,
    ADD CONSTRAINT cmp_project_alert_delivery_retries_channel_check
        CHECK (channel IN ('webhook','smtp','wecom','feishu','dingtalk')) NOT VALID;
