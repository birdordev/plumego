SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_node_scheduling_intents
    ADD COLUMN admission_cluster_version text,
    ADD COLUMN admission_version_observed_at timestamptz,
    ADD CONSTRAINT cmp_node_scheduling_admission_version CHECK (
        (admission_cluster_version IS NULL AND admission_version_observed_at IS NULL)
        OR (admission_cluster_version IS NOT NULL AND admission_cluster_version<>''
            AND admission_version_observed_at IS NOT NULL)
    );
