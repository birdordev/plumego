, observed AS MATERIALIZED (
    SELECT m.scope_id::text||'/'||m.cluster_id||'/'||workload.uid AS subject_id,
        m.cluster_id,m.account_id,m.region,workload.rollout_state
    FROM monitored AS m CROSS JOIN LATERAL jsonb_to_recordset(m.workloads) AS workload(uid text,kind text,rollout_state text)
    WHERE workload.kind='Deployment'
), closing AS (
    SELECT a.alert_id,CASE WHEN w.rollout_state='complete' THEN 'aligned' ELSE 'monitoring_ended' END AS reason
    FROM cmp_project_alerts AS a
    LEFT JOIN monitored AS m ON (m.account_id,m.region,m.cluster_id)=(a.account_id,a.region,a.asset_id)
    LEFT JOIN observed AS w ON w.subject_id=a.subject_id
    WHERE (a.tenant_id,a.project_id)=($1,$2) AND a.rule='kubernetes_deployment_rollout_deadline' AND a.resolved_at IS NULL
        AND (m.scope_id IS NULL OR (m.workloads IS NOT NULL AND (
            w.subject_id IS NULL OR w.rollout_state IN ('complete','scaled_to_zero')
        )))
), resolved AS (
    UPDATE cmp_project_alerts AS a
    SET resolved_at=GREATEST(clock_timestamp(),a.opened_at,a.acknowledged_at),revision=a.revision+1,resolution_reason=c.reason
    FROM closing AS c WHERE a.alert_id=c.alert_id AND a.resolved_at IS NULL
)
INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,asset_id,resource_kind,account_id,region,source_status)
SELECT $1,$2,'kubernetes_deployment_rollout_deadline',w.subject_id,w.cluster_id,'kubernetes-cluster',w.account_id,w.region,'deadline_exceeded'
FROM observed AS w WHERE w.rollout_state='deadline_exceeded'
ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING;
