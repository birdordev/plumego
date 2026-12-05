SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_resize_intents
    ADD COLUMN previous_request_id text NOT NULL DEFAULT ''
    CHECK (previous_request_id = '' OR previous_request_id ~ '^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$');
