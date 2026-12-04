WITH due AS (
    SELECT tenant_id,project_id FROM cmp_project_alert_checks WHERE next_at<=statement_timestamp()
    ORDER BY next_at,tenant_id,project_id LIMIT 1 FOR UPDATE SKIP LOCKED
), project AS (
    UPDATE cmp_project_alert_checks AS c SET next_at=statement_timestamp()+interval '30 seconds'
    FROM due WHERE (c.tenant_id,c.project_id)=(due.tenant_id,due.project_id)
    RETURNING c.tenant_id,c.project_id
), inventory_status AS MATERIALIZED (
    SELECT s.schedule_id::text AS subject_id,s.account_id,s.region,s.kind,s.last_outcome,s.scheduled_at,
        a.mode IN ('read_only','write_enabled') AS readable,
        CASE WHEN s.last_verified_failure_revision=a.credential_revision
            AND s.last_verified_failure_at=s.last_finished_at
            AND s.last_verified_failure_at BETWEEN s.scheduled_at AND statement_timestamp() THEN s.failures ELSE 0 END AS failures,
        GREATEST(
            CASE WHEN i.completed_credential_revision=a.credential_revision
                AND i.completed_at BETWEEN s.scheduled_at AND statement_timestamp() THEN i.completed_at END,
            CASE WHEN s.last_verified_success_revision=a.credential_revision
                AND s.last_verified_success_at BETWEEN s.scheduled_at AND statement_timestamp() THEN s.last_verified_success_at END
        ) AS completed_at,
        statement_timestamp()-make_interval(secs=>GREATEST(3*s.interval_seconds,900)) AS stale_at
    FROM project AS p
    JOIN cmp_cloud_accounts AS a USING (tenant_id,project_id)
    JOIN cmp_inventory_schedules AS s USING (tenant_id,account_id)
    LEFT JOIN cmp_inventory_scopes AS i ON s.target_id=''
        AND (i.tenant_id,i.account_id,i.region,i.kind)=(s.tenant_id,s.account_id,s.region,s.kind)
    WHERE s.enabled AND s.kind<>'instance-idle' AND a.mode IN ('pending','read_only','write_enabled')
), candidates (rule,subject_id,resource_kind,account_id,region,source_status) AS MATERIALIZED (
    SELECT CASE WHEN o.status='needs_review' THEN 'operation_review' ELSE 'operation_delayed' END,
        o.operation_id,o.resource_kind,o.account_id,o.region,o.status
    FROM project AS p JOIN cmp_instance_operations AS o USING (tenant_id,project_id)
    WHERE o.status='needs_review'
       OR (o.status='queued' AND COALESCE(o.updated_at,o.created_at)<=statement_timestamp()-interval '10 minutes')
       OR (o.status IN ('awaiting_approval','applying','observing')
           AND COALESCE(o.updated_at,o.created_at)<=statement_timestamp()-interval '30 minutes'
           AND (o.status<>'awaiting_approval' OR NOT EXISTS (SELECT 1 FROM cmp_operation_approval_deadlines AS d
               WHERE d.operation_id=o.operation_id AND d.pending AND d.expires_at<=statement_timestamp())))
    UNION ALL
    SELECT 'scan_failures',subject_id,kind,account_id,region,last_outcome
    FROM inventory_status WHERE readable AND failures>=3 AND last_outcome IN ('failure','throttled')
    UNION ALL
    SELECT 'scan_stale',subject_id,kind,account_id,region,'stale'
    FROM inventory_status WHERE readable AND COALESCE(completed_at,scheduled_at)<=stale_at
), closing AS (
    SELECT a.alert_id,CASE WHEN a.rule IN ('scan_failures','scan_stale') THEN
        CASE WHEN i.subject_id IS NULL OR i.scheduled_at>a.opened_at THEN 'monitoring_ended' ELSE 'aligned' END
    END AS reason
    FROM project AS p JOIN cmp_project_alerts AS a USING (tenant_id,project_id)
    LEFT JOIN inventory_status AS i ON a.rule IN ('scan_failures','scan_stale') AND i.subject_id=a.subject_id
    WHERE a.resolved_at IS NULL
        AND ((a.rule IN ('operation_review','operation_delayed')
            AND NOT EXISTS (SELECT 1 FROM candidates AS c WHERE (c.rule,c.subject_id)=(a.rule,a.subject_id)))
             OR (a.rule IN ('scan_failures','scan_stale') AND (
                i.subject_id IS NULL OR i.scheduled_at>a.opened_at
                OR (i.readable AND i.completed_at>=a.opened_at AND (
                    (a.rule='scan_failures' AND i.last_outcome='success')
                    OR (a.rule='scan_stale' AND i.completed_at>i.stale_at)
                ))
             )))
), resolved AS (
    UPDATE cmp_project_alerts AS a
    SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),revision=a.revision+1,resolution_reason=c.reason
    FROM closing AS c WHERE a.alert_id=c.alert_id AND a.resolved_at IS NULL
    RETURNING a.rule,a.subject_id
), opened AS (
    INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT p.tenant_id,p.project_id,c.rule,c.subject_id,c.resource_kind,c.account_id,c.region,c.source_status
    FROM project AS p CROSS JOIN candidates AS c
    -- 重新启用后再次达到门槛的计划，先完成旧启用期结案，下一轮再打开新告警。
    WHERE NOT EXISTS (SELECT 1 FROM resolved AS r WHERE (r.rule,r.subject_id)=(c.rule,c.subject_id))
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
)
SELECT tenant_id,project_id FROM project
