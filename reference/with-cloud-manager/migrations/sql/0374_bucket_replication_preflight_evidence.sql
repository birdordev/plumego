SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_operation_events
    DROP CONSTRAINT cmp_operation_preflight_evidence_check,
    ADD CONSTRAINT cmp_operation_preflight_evidence_check CHECK (
        (preflight_evidence_reason IS NULL AND preflight_worker_revision IS NULL)
        OR (status='failed' AND dispatch_worker_revision IS NULL
            AND preflight_evidence_reason IS NOT NULL
            AND preflight_evidence_reason IN ('workload_scale_managed_by_hpa', 'bucket_versioning_retention_protected', 'bucket_versioning_replication_protected')
            AND preflight_worker_revision IS NOT NULL AND preflight_worker_revision ~ '^([0-9a-f]{40}|[0-9a-f]{64})$')
    ) NOT VALID;
