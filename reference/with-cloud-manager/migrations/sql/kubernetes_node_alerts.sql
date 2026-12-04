, observed AS MATERIALIZED (
    SELECT m.scope_id::text||'/'||m.cluster_id||'/'||node.uid AS subject_id,m.cluster_id,m.account_id,m.region,node.ready,node.conditions
    FROM monitored AS m CROSS JOIN LATERAL jsonb_to_recordset(m.nodes) AS node(uid text,ready text,conditions jsonb)
), closing AS (
    SELECT a.alert_id,CASE WHEN m.scope_id IS NULL OR n.subject_id IS NULL THEN 'monitoring_ended' ELSE 'aligned' END AS reason
    FROM cmp_project_alerts AS a
    LEFT JOIN monitored AS m ON (m.account_id,m.region,m.cluster_id)=(a.account_id,a.region,a.asset_id)
    LEFT JOIN observed AS n ON n.subject_id=CASE a.rule
        WHEN 'kubernetes_node_condition' THEN left(a.subject_id,-length(a.source_status)-1)
        ELSE a.subject_id END
    WHERE (a.tenant_id,a.project_id)=($1,$2) AND a.rule IN ('kubernetes_node_not_ready','kubernetes_node_condition')
        AND a.resolved_at IS NULL AND (m.scope_id IS NULL OR (m.nodes IS NOT NULL AND (
            n.subject_id IS NULL OR (n.ready='True' AND (
                a.rule='kubernetes_node_not_ready' OR n.conditions->>a.source_status='False'
            ))
        )))
), resolved AS (
    UPDATE cmp_project_alerts AS a
    SET resolved_at=GREATEST(clock_timestamp(),a.opened_at,a.acknowledged_at),revision=a.revision+1,resolution_reason=c.reason
    FROM closing AS c WHERE a.alert_id=c.alert_id AND a.resolved_at IS NULL
)
INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,asset_id,resource_kind,account_id,region,source_status)
SELECT $1,$2,'kubernetes_node_not_ready',n.subject_id,n.cluster_id,'kubernetes-cluster',n.account_id,n.region,'not_ready'
FROM observed AS n WHERE n.ready IN ('False','Unknown')
UNION ALL
SELECT $1,$2,'kubernetes_node_condition',n.subject_id||'/'||finding.code,n.cluster_id,'kubernetes-cluster',n.account_id,n.region,finding.code
FROM observed AS n
CROSS JOIN (VALUES ('memory_pressure'),('disk_pressure'),('pid_pressure'),('network_unavailable')) AS finding(code)
WHERE n.conditions->>finding.code='True'
ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING;
