SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_workload_restart_intents
    ADD COLUMN admission_cluster_version text,
    ADD COLUMN admission_version_observed_at timestamptz,
    ADD CONSTRAINT cmp_workload_restart_admission_version CHECK (
        (admission_cluster_version IS NULL AND admission_version_observed_at IS NULL)
        OR (admission_cluster_version IS NOT NULL AND admission_version_observed_at IS NOT NULL
            AND length(admission_cluster_version) BETWEEN 1 AND 96));
