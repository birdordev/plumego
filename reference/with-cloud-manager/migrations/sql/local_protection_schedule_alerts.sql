WITH clock AS (
    SELECT statement_timestamp() AS now,
           statement_timestamp()-$3::bigint*interval '1 second' AS freshness_cutoff
), connectors AS MATERIALIZED (
    SELECT c.connector_id,c.revoked_at,c.resources,
           COALESCE(c.last_seen_at>=clock.freshness_cutoff AND c.observed_at>=clock.freshness_cutoff,false) AS current
    FROM cmp_local_connectors c CROSS JOIN clock
    WHERE (c.tenant_id,c.project_id)=($1,$2)
), receipts AS MATERIALIZED (
    SELECT c.connector_id||'/'||(r.item->>'name') AS subject,c.current,c.revoked_at,
           r.item #>> '{protection,status}' AS observed_state,
           r.item #>> '{protection,receipt,current,state}' AS state,
           r.item #>> '{protection,receipt,current,quota_limit}' AS quota_limit,
           (r.item #>> '{protection,receipt,remote_required}')::boolean AS remote_required,
           r.item #>> '{protection,receipt,current,remote_verification}' AS remote_verification,
           (r.item #>> '{protection,receipt,current,slot}')::timestamptz AS slot,
           (r.item #>> '{protection,receipt,current,started_at}')::timestamptz AS started,
           (r.item #>> '{protection,receipt,current,finished_at}')::timestamptz AS finished,
           (r.item #>> '{protection,receipt,next_due}')::timestamptz AS next_due,
           (r.item #>> '{protection,next_due}')::timestamptz AS schedule_next_due,
           (r.item #>> '{protection,active_at}')::timestamptz AS schedule_active_at,
           (r.item #>> '{protection,expected_slot}')::timestamptz AS expected_slot
    FROM connectors c CROSS JOIN LATERAL jsonb_array_elements(c.resources) r(item)
    WHERE c.resources @> '[{"kind":"protection-schedule"}]'::jsonb AND r.item->>'kind'='protection-schedule'
), sources AS MATERIALIZED (
    SELECT r.*,
           CASE WHEN r.schedule_active_at IS NULL OR r.slot>=r.schedule_active_at THEN
                CASE WHEN r.state IN ('capture_failed','remote_failed') THEN r.finished
                     WHEN r.state='running' AND r.observed_state='interrupted' THEN r.started END
           END AS failure_at,
           GREATEST(
               CASE WHEN r.schedule_next_due IS NULL AND r.next_due+$4::bigint*interval '1 second'<=clock.now THEN r.next_due END,
               CASE WHEN (r.slot IS NULL OR r.slot<r.expected_slot)
                    AND r.expected_slot+$4::bigint*interval '1 second'<=clock.now THEN r.expected_slot END
           ) AS missed_slot
    FROM receipts r CROSS JOIN clock
), opened AS (
    INSERT INTO cmp_project_alerts AS a
        (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status,protection_attempt_floor,protection_slot_floor)
    SELECT $1,$2,'local_protection_schedule_unhealthy',subject,'protection-schedule','','',
           CASE WHEN missed_slot IS NOT NULL THEN 'overdue'
                WHEN state='running' THEN 'interrupted'
                WHEN state='capture_failed' AND quota_limit IN ('snapshot_count','snapshot_bytes') THEN quota_limit
                ELSE state END,failure_at,missed_slot
    FROM sources s
    WHERE s.current AND s.revoked_at IS NULL AND (s.failure_at IS NOT NULL OR s.missed_slot IS NOT NULL)
      AND NOT EXISTS (
        SELECT FROM cmp_project_alerts previous
        WHERE (previous.tenant_id,previous.project_id,previous.rule,previous.subject_id)
              =($1,$2,'local_protection_schedule_unhealthy',s.subject)
          AND previous.resolved_at IS NOT NULL AND previous.resolution_reason='aligned'
          AND (s.failure_at IS NULL OR s.failure_at<=previous.protection_attempt_floor)
          AND (s.missed_slot IS NULL OR s.missed_slot<=previous.protection_slot_floor)
      )
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO UPDATE SET
        protection_attempt_floor=GREATEST(a.protection_attempt_floor,EXCLUDED.protection_attempt_floor),
        protection_slot_floor=GREATEST(a.protection_slot_floor,EXCLUDED.protection_slot_floor)
    WHERE EXCLUDED.protection_attempt_floor>COALESCE(a.protection_attempt_floor,'-infinity')
       OR EXCLUDED.protection_slot_floor>COALESCE(a.protection_slot_floor,'-infinity')
), closing AS (
    SELECT a.alert_id,
           CASE WHEN s.subject IS NULL OR c.revoked_at IS NOT NULL THEN 'monitoring_ended' ELSE 'aligned' END AS reason, s.finished,s.slot
    FROM cmp_project_alerts a
    LEFT JOIN connectors c ON c.connector_id=split_part(a.subject_id,'/',1)
    LEFT JOIN sources s ON s.subject=a.subject_id
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'local_protection_schedule_unhealthy') AND a.resolved_at IS NULL
      AND (c.connector_id IS NULL OR c.revoked_at IS NOT NULL OR
           (c.current AND (s.subject IS NULL OR
                (s.state='complete' AND s.missed_slot IS NULL AND (s.schedule_active_at IS NULL OR s.slot>=s.schedule_active_at)
                    AND (a.source_status<>'interrupted' OR NOT s.remote_required OR s.remote_verification='payload')
                    AND (a.protection_attempt_floor IS NULL OR
                         (s.finished>a.protection_attempt_floor AND s.remote_verification IS DISTINCT FROM 'manifest'))
                    AND (a.protection_slot_floor IS NULL OR s.slot>=a.protection_slot_floor)))))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1,
    protection_attempt_floor=CASE WHEN closing.reason='aligned' THEN closing.finished ELSE a.protection_attempt_floor END,
    protection_slot_floor=CASE WHEN closing.reason='aligned' THEN closing.slot ELSE a.protection_slot_floor END
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL;
