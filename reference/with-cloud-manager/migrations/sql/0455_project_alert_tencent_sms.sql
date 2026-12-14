SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_event_sinks
    DROP CONSTRAINT cmp_operation_event_sinks_alert_chat_channel_check,
    ADD CONSTRAINT cmp_operation_event_sinks_alert_chat_channel_check
        CHECK (alert_chat_channel IN ('wecom','feishu','dingtalk','tencent_sms')) NOT VALID;

ALTER TABLE cmp_project_alert_delivery_retries
    DROP CONSTRAINT cmp_project_alert_delivery_retries_channel_check,
    ADD CONSTRAINT cmp_project_alert_delivery_retries_channel_check
        CHECK (channel IN ('webhook','smtp','wecom','feishu','dingtalk','tencent_sms')) NOT VALID;

CREATE TABLE cmp_sms_dispatch_guards (
    sink_id text NOT NULL,
    event_id uuid NOT NULL,
    lease_token text NOT NULL,
    PRIMARY KEY (sink_id,event_id),
    FOREIGN KEY (sink_id,event_id) REFERENCES cmp_operation_event_outbox (sink_id,public_id) ON DELETE CASCADE
);
