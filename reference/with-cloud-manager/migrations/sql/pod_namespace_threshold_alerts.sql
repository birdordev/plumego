WITH configured AS MATERIALIZED (
    SELECT r.cluster_id,r.namespace,r.condition,r.minimum_pods,r.duration_minutes,s.site,s.published,s.observed_at,
           r.cluster_id||'/'||r.namespace||'/'||r.condition AS subject,
           r.enabled AND c.revoked_at IS NULL AS monitored,
           COALESCE(s.observed_at>=statement_timestamp()-interval '3 minutes',false) AS fresh,
           s.threshold_observed_since<=s.observed_at-r.duration_minutes*interval '1 minute' AS continuous
    FROM cmp_pod_namespace_threshold_rules r
    JOIN cmp_pod_monitor_scopes s USING (tenant_id,project_id,cluster_id,namespace)
    JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
    WHERE (r.tenant_id,r.project_id)=($1,$2)
), states AS MATERIALIZED (
    SELECT r.*, evidence.sustained, evidence.possible
    FROM configured r
    LEFT JOIN LATERAL (
        SELECT count(*) FILTER (WHERE p.state=r.condition
            AND p.state_since<=r.observed_at-r.duration_minutes*interval '1 minute') AS sustained,
            count(*) AS possible
        FROM cmp_pod_monitor_pods p
        WHERE (p.tenant_id,p.project_id,p.cluster_id,p.namespace,p.generation)=($1,$2,r.cluster_id,r.namespace,r.published)
            AND p.state IN (r.condition,'unknown')
            AND r.monitored AND r.fresh
    ) evidence ON true
), opened AS (
    INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,'kubernetes_pod_namespace_threshold',subject,'kubernetes-pod-namespace','',site,condition
    FROM states WHERE monitored AND fresh AND continuous AND sustained>=minimum_pods
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING
), closing AS (
    SELECT a.alert_id,CASE WHEN s.monitored THEN 'aligned' ELSE 'monitoring_ended' END AS reason
    FROM cmp_project_alerts a LEFT JOIN states s ON s.subject=a.subject_id
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'kubernetes_pod_namespace_threshold') AND a.resolved_at IS NULL
        AND (s.subject IS NULL OR NOT s.monitored OR (s.fresh AND s.possible<s.minimum_pods))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
    resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL;
