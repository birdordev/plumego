SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_resize_intents
    ADD COLUMN audit_marker text NOT NULL DEFAULT '',
    ADD COLUMN audit_dispatched_at timestamptz,
    ADD CONSTRAINT cmp_instance_resize_audit_evidence CHECK (
        (audit_marker = '' AND audit_dispatched_at IS NULL) OR
        (audit_marker ~ '^plumego-cvm-resize/[a-z2-7]{26,64}$' AND audit_dispatched_at IS NOT NULL)
    );
