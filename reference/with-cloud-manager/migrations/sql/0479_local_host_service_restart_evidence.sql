SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_project_alerts
    ADD COLUMN service_restart_evidence jsonb,
    ADD CONSTRAINT cmp_project_alert_service_restart_evidence_scope CHECK (
        service_restart_evidence IS NULL OR (
            rule='linux_host_detail_threshold' AND resource_kind='linux-host' AND source_status='service_restart_increase'
            AND jsonb_typeof(service_restart_evidence)='object' AND pg_column_size(service_restart_evidence)<=4096
        )) NOT VALID;
