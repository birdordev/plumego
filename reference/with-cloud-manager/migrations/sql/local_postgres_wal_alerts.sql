WITH clock AS (
    SELECT statement_timestamp() AS now,
           statement_timestamp()-$3::bigint*interval '1 second' AS connector_cutoff,
           statement_timestamp()-$4::bigint*interval '1 second' AS sample_cutoff
), connectors AS MATERIALIZED (
    SELECT c.connector_id,c.revoked_at,c.resources,c.observed_at,
           COALESCE(c.last_seen_at>=clock.connector_cutoff AND c.observed_at>=clock.connector_cutoff,false) AS current
    FROM cmp_local_connectors c CROSS JOIN clock
    WHERE (c.tenant_id,c.project_id)=($1,$2)
), observations AS MATERIALIZED (
    SELECT c.connector_id||'/'||(r.item->>'name') AS subject,c.current,c.revoked_at,c.observed_at,
           r.item #>> '{postgres_wal,status}' AS status,
           r.item #>> '{postgres_wal,report,state}' AS state,
           (r.item #>> '{postgres_wal,report,checked_at}')::timestamptz AS checked_at,
           (r.item #>> '{postgres_wal,report,oldest_pending_at}')::timestamptz AS oldest_pending,
           (r.item #>> '{postgres_wal,max_backlog_age_seconds}')::integer*interval '1 second' AS max_backlog_age
    FROM connectors c CROSS JOIN LATERAL jsonb_array_elements(c.resources) r(item)
    WHERE c.resources @> '[{"kind":"postgres-wal-archive"}]'::jsonb AND r.item->>'kind'='postgres-wal-archive'
), sources AS MATERIALIZED (
    SELECT o.*,
           CASE
                WHEN o.status='unavailable' OR o.checked_at IS NULL OR o.checked_at>clock.now THEN 'unavailable'
                WHEN o.checked_at<=clock.sample_cutoff THEN 'stale'
                WHEN o.state IN ('disabled','failed','lagging','archive_unverified') THEN o.state
                WHEN o.state='backlog' AND o.oldest_pending+o.max_backlog_age<=clock.now THEN 'lagging'
           END AS finding,
           CASE WHEN o.checked_at<=clock.now THEN o.checked_at ELSE o.observed_at END AS evidence_at
    FROM observations o CROSS JOIN clock
), opened AS (
    INSERT INTO cmp_project_alerts AS a
        (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status,postgres_wal_health_floor)
    SELECT $1,$2,'local_postgres_wal_archive_unhealthy',s.subject,'postgres-wal-archive','','',s.finding,s.evidence_at
    FROM sources s
    WHERE s.current AND s.revoked_at IS NULL AND s.finding IS NOT NULL
      AND NOT EXISTS (
          SELECT FROM cmp_project_alerts previous
          WHERE (previous.tenant_id,previous.project_id,previous.rule,previous.subject_id)
                =($1,$2,'local_postgres_wal_archive_unhealthy',s.subject)
            AND previous.resolved_at IS NOT NULL AND previous.resolution_reason='aligned'
            AND (s.evidence_at<previous.postgres_wal_health_floor OR
                 (s.evidence_at=previous.postgres_wal_health_floor AND
                  (s.finding<>'stale' OR s.state IS DISTINCT FROM 'healthy')))
      )
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO UPDATE SET
        postgres_wal_health_floor=EXCLUDED.postgres_wal_health_floor
    WHERE EXCLUDED.postgres_wal_health_floor>a.postgres_wal_health_floor
), closing AS (
    SELECT a.alert_id,s.checked_at,
           CASE WHEN s.subject IS NULL OR c.revoked_at IS NOT NULL THEN 'monitoring_ended' ELSE 'aligned' END AS reason
    FROM cmp_project_alerts a
    LEFT JOIN connectors c ON c.connector_id=split_part(a.subject_id,'/',1)
    LEFT JOIN sources s ON s.subject=a.subject_id
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'local_postgres_wal_archive_unhealthy') AND a.resolved_at IS NULL
      AND (c.connector_id IS NULL OR c.revoked_at IS NOT NULL OR
           (c.current AND (s.subject IS NULL OR
                (s.finding IS NULL AND s.state='healthy' AND s.checked_at>a.postgres_wal_health_floor))))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1,
    postgres_wal_health_floor=CASE WHEN closing.reason='aligned' THEN closing.checked_at ELSE a.postgres_wal_health_floor END
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL;
