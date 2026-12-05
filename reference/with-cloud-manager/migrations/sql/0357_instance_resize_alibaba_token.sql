SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_resize_intents
    DROP CONSTRAINT cmp_instance_resize_audit_evidence,
    ADD CONSTRAINT cmp_instance_resize_audit_evidence CHECK (
        (audit_marker = '' AND audit_dispatched_at IS NULL) OR
        (audit_dispatched_at IS NOT NULL AND (
            audit_marker ~ '^plumego-cvm-resize/[a-z2-7]{26,64}$' OR
            audit_marker ~ '^plumego-ecs-resize-[a-z2-7]{26,45}$'
        ))
    ) NOT VALID;
