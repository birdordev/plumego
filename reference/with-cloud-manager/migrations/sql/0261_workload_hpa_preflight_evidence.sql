SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_operation_events
    ADD COLUMN preflight_evidence_reason text,
    ADD COLUMN preflight_worker_revision text,
    ADD CONSTRAINT cmp_operation_preflight_evidence_check CHECK (
        (preflight_evidence_reason IS NULL AND preflight_worker_revision IS NULL)
        OR (status='failed' AND dispatch_worker_revision IS NULL
            AND preflight_evidence_reason IS NOT NULL AND preflight_evidence_reason='workload_scale_managed_by_hpa'
            AND preflight_worker_revision IS NOT NULL AND preflight_worker_revision ~ '^([0-9a-f]{40}|[0-9a-f]{64})$')
    ) NOT VALID;
