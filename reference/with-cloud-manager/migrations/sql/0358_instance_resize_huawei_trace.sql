SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_resize_intents
    ADD COLUMN huawei_trace_request_id text NOT NULL DEFAULT '',
    ADD COLUMN huawei_trace_accepted_at timestamptz,
    ADD CONSTRAINT cmp_instance_resize_huawei_trace CHECK (
        (huawei_trace_request_id = '' AND huawei_trace_accepted_at IS NULL) OR
        (huawei_trace_request_id ~ '^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$' AND huawei_trace_accepted_at IS NOT NULL)
    ) NOT VALID;
