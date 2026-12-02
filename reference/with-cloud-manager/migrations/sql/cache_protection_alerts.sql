, candidates AS MATERIALIZED (
    SELECT account||'/'||region||'/'||id AS subject_id,id,account,region,backup_status,
        (inventory_available AND backup_status='ready' AND
            (NOT refresh_failed OR backup_observed_at>backup_finished_at)) AS coverage_restored,
        (inventory_available AND backup_status='unsupported') AS monitoring_ended
    FROM posture
), resolved AS (
    UPDATE cmp_project_alerts AS alert
    SET resolved_at=GREATEST(clock_timestamp(),alert.opened_at,alert.acknowledged_at),revision=alert.revision+1,
        resolution_reason=CASE WHEN EXISTS (SELECT 1 FROM candidates AS c
            WHERE c.subject_id=alert.subject_id AND c.coverage_restored) THEN 'aligned' ELSE 'monitoring_ended' END
    WHERE (alert.tenant_id,alert.project_id)=($1,$2) AND alert.rule='cache_backup_coverage' AND alert.resolved_at IS NULL
        AND NOT EXISTS (SELECT 1 FROM candidates AS c WHERE c.subject_id=alert.subject_id
            AND NOT (COALESCE(c.coverage_restored,false) OR c.monitoring_ended))
)
INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,asset_id,source_status)
SELECT $1,$2,'cache_backup_coverage',c.subject_id,'cache-instance',c.account,c.region,c.id,c.backup_status
FROM candidates AS c WHERE c.backup_status IN ('missing','outdated')
ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING;
