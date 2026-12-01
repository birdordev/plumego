SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_workload_scale_intents
    ADD COLUMN admission_snapshot_id uuid,
    ADD COLUMN admission_cluster_version text,
    ADD CONSTRAINT cmp_workload_scale_admission_version_requires_snapshot
        CHECK (admission_cluster_version IS NULL OR admission_snapshot_id IS NOT NULL);
