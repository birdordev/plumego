WITH configs AS MATERIALIZED (
    SELECT r.connector_id,r.engine,r.group_key,r.minimum_containers,r.duration_minutes,
           r.connector_id||'/'||r.engine||'/'||r.group_key AS subject,
           r.enabled AND c.revoked_at IS NULL AS monitored,
           NOT s.unavailable AND s.observed_at BETWEEN statement_timestamp()-interval '90 seconds' AND statement_timestamp() AS fresh,
           s.observed_at
    FROM cmp_container_threshold_rules r
    JOIN cmp_container_monitor_sources s USING (tenant_id,project_id,connector_id,engine)
    JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
    WHERE (r.tenant_id,r.project_id)=($1,$2)
), observations AS MATERIALIZED (
    SELECT s.connector_id,s.engine,COALESCE(NULLIF(item.compose_project,''),'_standalone') AS group_key,
           (s.unhealthy_since->>item.id)::timestamptz AS unhealthy_since,item.state='unknown' AS unknown_state
    FROM cmp_container_monitor_sources s
    CROSS JOIN LATERAL jsonb_to_recordset(s.containers) AS item(id text,compose_project text,state text)
    WHERE (s.tenant_id,s.project_id)=($1,$2)
        AND EXISTS (SELECT 1 FROM configs r WHERE (r.connector_id,r.engine)=(s.connector_id,s.engine) AND r.monitored AND r.fresh)
), states AS MATERIALIZED (
    SELECT r.subject,r.engine,r.monitored,r.fresh,r.minimum_containers,
           count(*) FILTER (WHERE o.unhealthy_since<=r.observed_at-r.duration_minutes*interval '1 minute') AS sustained,
           count(*) FILTER (WHERE o.unhealthy_since IS NOT NULL OR o.unknown_state) AS possible
    FROM configs r
    LEFT JOIN observations o ON (o.connector_id,o.engine)=(r.connector_id,r.engine)
        AND (r.group_key='_all' OR r.group_key=o.group_key)
    GROUP BY r.subject,r.engine,r.monitored,r.fresh,r.minimum_containers
), opened AS (
    INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,'container_group_threshold',subject,'container-engine','',engine,'unhealthy'
    FROM states WHERE monitored AND fresh AND sustained>=minimum_containers
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
), closing AS (
    SELECT a.alert_id,CASE WHEN s.monitored THEN 'aligned' ELSE 'monitoring_ended' END AS reason
    FROM cmp_project_alerts a LEFT JOIN states s ON s.subject=a.subject_id
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'container_group_threshold') AND a.resolved_at IS NULL
        AND (s.subject IS NULL OR NOT s.monitored OR (s.fresh AND s.possible<s.minimum_containers))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL;
