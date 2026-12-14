WITH matched AS MATERIALIZED (
    SELECT subject,count(DISTINCT connector_id) AS sites,max(observed_through) AS newest
    FROM cmp_local_firewall_scan_recent_sources
    WHERE (tenant_id,project_id)=($1,$2)
    GROUP BY subject HAVING count(DISTINCT connector_id)>1
), active AS MATERIALIZED (
    SELECT a.alert_id,a.subject_id,m.subject IS NOT NULL AS matched
    FROM cmp_project_alerts a LEFT JOIN matched m ON m.subject=a.subject_id
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'firewall_scan_correlated') AND a.resolved_at IS NULL
), closed AS (
    UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),
        resolution_reason='monitoring_ended',revision=a.revision+1
    FROM active WHERE a.alert_id=active.alert_id AND NOT active.matched AND a.resolved_at IS NULL
)
INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
SELECT $1,$2,'firewall_scan_correlated',m.subject,'site-firewall','','','correlated'
FROM matched m WHERE NOT EXISTS (SELECT FROM active a WHERE a.subject_id=m.subject)
ORDER BY m.sites DESC,m.newest DESC,m.subject
LIMIT GREATEST(0,20-(SELECT count(*) FROM active WHERE matched))
ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING;
