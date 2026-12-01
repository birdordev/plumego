SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_console_grants
    ADD COLUMN relay_open boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT cmp_console_grant_relay_open
        CHECK (NOT relay_open OR ssh_key_hash IS NULL);

UPDATE cmp_instance_console_grants
SET relay_open=true
WHERE ssh_key_hash IS NULL AND status='in_use' AND expires_at>statement_timestamp();

CREATE INDEX cmp_console_grants_management_active
    ON cmp_instance_console_grants (scope_id,asset_id,expires_at)
    WHERE status IN ('awaiting_approval','approved','in_use') OR (status='revoked' AND relay_open);
