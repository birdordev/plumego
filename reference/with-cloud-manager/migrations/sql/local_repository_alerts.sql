WITH connectors AS MATERIALIZED (
    SELECT connector_id,revoked_at,resources,
           COALESCE(LEAST(last_seen_at,observed_at)>=statement_timestamp()-$3::bigint*interval '1 second'
               AND last_seen_at IS NOT NULL AND observed_at IS NOT NULL,false) AS current
    FROM cmp_local_connectors WHERE (tenant_id,project_id)=($1,$2)
), reports AS (
    SELECT c.connector_id||'/'||(r.item->>'name') AS subject,c.current,c.revoked_at,
           (audit->>'checked_at')::timestamptz AS checked,audit->>'state' AS state,audit->'usage' AS u
    FROM connectors c CROSS JOIN LATERAL jsonb_array_elements(c.resources) r(item)
    CROSS JOIN LATERAL (SELECT r.item #> '{protection,audit}' AS audit) AS observation
    WHERE r.item->>'kind'='protection-schedule' AND audit IS NOT NULL
), sources AS MATERIALIZED (
    SELECT subject,current,revoked_at,checked,state,(u->>'retention')::boolean AS retention,
        array_remove(ARRAY[
            CASE WHEN state='failed' THEN 'audit_failed' END,
            CASE WHEN checked<statement_timestamp()-interval '24 hours' THEN 'audit_stale' END,
            CASE WHEN (u->>'max_snapshots')::bigint>0 AND (u->>'snapshots')::bigint>=(u->>'max_snapshots')::bigint
                 THEN 'snapshot_count' END,
            CASE WHEN (u->>'max_bytes')::numeric>0 AND (u->>'published_bytes')::numeric+
                      (u->>'staged_bytes')::numeric+(u->>'retired_bytes')::numeric>=(u->>'max_bytes')::numeric
                 THEN 'snapshot_bytes' END,
            CASE WHEN (u->>'unresolved_protected')::bigint>0 THEN 'protection_blocked' END,
            CASE WHEN (u->>'unverified')::bigint>0 THEN 'unverified' END,
            CASE WHEN (u->>'blocked_reclaim')::bigint>0 THEN 'reclaim_blocked' END
        ],NULL) AS reasons
    FROM reports
), opened AS (
    INSERT INTO cmp_project_alerts AS a
        (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status,repository_checked_at)
    SELECT $1,$2,'local_repository_unhealthy',s.subject||'/'||reason,'protection-schedule','','',reason,s.checked
    FROM sources s CROSS JOIN LATERAL unnest(s.reasons) triggers(reason)
    WHERE s.current AND s.revoked_at IS NULL AND NOT EXISTS (
        SELECT FROM cmp_project_alerts previous
        WHERE (previous.tenant_id,previous.project_id,previous.rule,previous.subject_id)
            =($1,$2,'local_repository_unhealthy',s.subject||'/'||reason)
          AND previous.resolved_at IS NOT NULL AND previous.resolution_reason='aligned'
          AND (previous.repository_checked_at>s.checked OR
              (reason<>'audit_stale' AND previous.repository_checked_at=s.checked))
    )
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO UPDATE SET
        repository_checked_at=EXCLUDED.repository_checked_at
    WHERE EXCLUDED.repository_checked_at>a.repository_checked_at
), closing AS (
    SELECT a.alert_id,s.checked,
        CASE WHEN s.subject IS NULL OR c.revoked_at IS NOT NULL THEN 'monitoring_ended' ELSE 'aligned' END AS reason
    FROM cmp_project_alerts a
    LEFT JOIN connectors c ON c.connector_id=split_part(a.subject_id,'/',1)
    LEFT JOIN sources s ON s.subject||'/'||a.source_status=a.subject_id
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'local_repository_unhealthy') AND a.resolved_at IS NULL
      AND (c.connector_id IS NULL OR c.revoked_at IS NOT NULL OR
          (c.current AND (s.subject IS NULL OR
              (s.state='complete' AND s.checked>a.repository_checked_at AND NOT 'audit_stale'=ANY(s.reasons)
                  AND (s.retention OR a.source_status NOT IN ('unverified','reclaim_blocked','protection_blocked'))
                  AND NOT a.source_status=ANY(s.reasons)))))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1,
    repository_checked_at=COALESCE(closing.checked,a.repository_checked_at)
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL;
