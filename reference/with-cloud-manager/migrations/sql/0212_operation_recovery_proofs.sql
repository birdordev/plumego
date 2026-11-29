SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_recovery_fence_events
    ADD COLUMN proof_sha256 bytea,
    ADD COLUMN verified_operations bigint,
    ADD CONSTRAINT cmp_operation_recovery_fence_event_proof CHECK (
        (action='freeze' AND proof_sha256 IS NULL AND verified_operations IS NULL)
        OR (action='thaw' AND proof_sha256 IS NOT NULL AND octet_length(proof_sha256)=32
            AND verified_operations IS NOT NULL AND verified_operations>=0)
    ) NOT VALID;
