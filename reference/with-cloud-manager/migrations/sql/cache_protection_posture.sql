, evidence AS MATERIALIZED (
    SELECT id,name,account,region,provider,product,engine,inventory_available,backup_supported,
        backup_observed_at,backup_schedule,
        CASE WHEN refresh_verified THEN schedule_outcome END AS backup_outcome,
        CASE WHEN refresh_verified THEN schedule_finish END AS backup_finished_at,
        CASE WHEN NOT backup_supported OR NOT inventory_available OR backup_observed_at IS NULL
                OR backup_observed_at < observed_after THEN NULL
             WHEN coverage_refresh_started_at=refresh_started_at
                AND (coverage_expires_at IS NULL OR coverage_expires_at>transaction_timestamp()) THEN coverage_ready_at
             ELSE (SELECT max(backup.started_at)
                   FROM jsonb_to_recordset(backups) AS backup(status text,scope text,restorable boolean,
                        started_at timestamptz,ended_at timestamptz,expires_at timestamptz)
                   WHERE backup.status='ready' AND backup.scope IN ('instance','cluster')
                       AND backup.restorable IS DISTINCT FROM false
                       AND backup.started_at <= window_end AND (backup.ended_at IS NULL OR backup.ended_at <= window_end)
                       AND (backup.expires_at IS NULL OR backup.expires_at>transaction_timestamp()))
        END AS latest_ready_at,
        observed_after,evidence_after
    FROM visible CROSS JOIN limits
), posture AS (
    SELECT *, CASE WHEN NOT backup_supported THEN 'unsupported'
             WHEN NOT inventory_available OR backup_observed_at IS NULL THEN 'unobserved'
             WHEN backup_observed_at < observed_after THEN 'stale'
             WHEN latest_ready_at IS NULL THEN 'missing'
             WHEN latest_ready_at < evidence_after THEN 'outdated'
             ELSE 'ready' END AS backup_status,
        inventory_available AND COALESCE(backup_schedule AND backup_outcome IN ('failure','throttled'),false) AS refresh_failed
    FROM evidence
)
