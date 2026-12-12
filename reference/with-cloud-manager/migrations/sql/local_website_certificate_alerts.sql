WITH sources AS MATERIALIZED (
    SELECT s.connector_id,s.source,s.sites,c.revoked_at,
        s.available AND s.last_attempt>=statement_timestamp()-interval '4 minutes'
            AND COALESCE(c.last_seen_at>=statement_timestamp()-interval '90 seconds',false) AS fresh
    FROM cmp_local_website_certificates s JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
    WHERE (s.tenant_id,s.project_id)=($1,$2) AND s.last_attempt>=statement_timestamp()-interval '7 days'
), sites AS MATERIALIZED (
    SELECT s.connector_id,s.source,r.domain,
        CASE WHEN r.tls='unavailable' THEN 'tls_unavailable'
             WHEN r.tls='expires_soon' THEN 'expires_soon'
             WHEN r.http_status NOT BETWEEN 200 AND 299 THEN 'https_unhealthy' END AS issue
    FROM sources s CROSS JOIN LATERAL jsonb_to_recordset(s.sites) r(domain text,tls text,http_status integer)
    WHERE s.fresh AND s.revoked_at IS NULL
), issues AS (
    SELECT connector_id||'/'||source AS subject,'monitor_unavailable' AS issue
    FROM sources WHERE NOT fresh AND revoked_at IS NULL
    UNION ALL
    SELECT connector_id||'/'||source||'/'||domain,issue FROM sites WHERE issue IS NOT NULL
), opened AS (
    INSERT INTO cmp_project_alerts AS existing
        (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,'website_tls_health',subject,'website-certificate','','',issue FROM issues
    ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL
    DO UPDATE SET source_status=EXCLUDED.source_status,revision=existing.revision+1
        WHERE existing.source_status IS DISTINCT FROM EXCLUDED.source_status
), closing AS (
    SELECT a.alert_id,CASE WHEN s.connector_id IS NULL OR s.revoked_at IS NOT NULL OR
            (split_part(a.subject_id,'/',3)<>'' AND site.domain IS NULL)
        THEN 'monitoring_ended' ELSE 'aligned' END AS reason
    FROM cmp_project_alerts a
    LEFT JOIN sources s ON
        (s.connector_id,s.source)=(split_part(a.subject_id,'/',1),split_part(a.subject_id,'/',2))
    LEFT JOIN sites site ON
        (site.connector_id,site.source,site.domain)=(s.connector_id,s.source,split_part(a.subject_id,'/',3))
    WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'website_tls_health')
        AND a.resolved_at IS NULL AND (s.connector_id IS NULL OR s.revoked_at IS NOT NULL OR
        (s.fresh AND (site.domain IS NULL OR site.issue IS NULL)))
)
UPDATE cmp_project_alerts a SET resolved_at=GREATEST(statement_timestamp(),a.opened_at,a.acknowledged_at),resolution_reason=closing.reason,revision=a.revision+1
FROM closing WHERE a.alert_id=closing.alert_id AND a.resolved_at IS NULL
