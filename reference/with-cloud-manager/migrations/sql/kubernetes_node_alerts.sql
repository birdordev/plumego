, observed AS MATERIALIZED (
    SELECT m.scope_id::text||'/'||m.cluster_id||'/'||node.uid AS subject_id,m.cluster_id,m.account_id,m.region,node.ready
    FROM monitored AS m CROSS JOIN LATERAL jsonb_to_recordset(m.nodes) AS node(uid text,ready text)
), closing AS (
    SELECT a.alert_id,CASE WHEN n.ready='True' THEN 'aligned' ELSE 'monitoring_ended' END AS reason
    FROM cmp_project_alerts AS a
    LEFT JOIN monitored AS m ON (m.account_id,m.region,m.cluster_id)=(a.account_id,a.region,a.asset_id)
    LEFT JOIN observed AS n ON n.subject_id=a.subject_id
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'kubernetes_node_not_ready') AND a.resolved_at IS NULL
        AND (m.scope_id IS NULL OR (m.nodes IS NOT NULL AND (n.subject_id IS NULL OR n.ready='True')))
), resolved AS (
    UPDATE cmp_project_alerts AS a
    SET resolved_at=GREATEST(clock_timestamp(),a.opened_at,a.acknowledged_at),revision=a.revision+1,resolution_reason=c.reason
    FROM closing AS c WHERE a.alert_id=c.alert_id AND a.resolved_at IS NULL
)
INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,asset_id,resource_kind,account_id,region,source_status)
SELECT $1,$2,'kubernetes_node_not_ready',n.subject_id,n.cluster_id,'kubernetes-cluster',n.account_id,n.region,'not_ready'
FROM observed AS n WHERE n.ready IN ('False','Unknown')
ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING;
