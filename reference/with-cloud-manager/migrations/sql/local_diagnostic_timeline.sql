WITH pod_scopes AS MATERIALIZED (
    SELECT cluster_id,namespace
    FROM cmp_pod_monitor_scopes
    WHERE (tenant_id,project_id,connector_id)=($1,$2,$3)
), certificate_samples AS MATERIALIZED (
    SELECT source,observed_at,gateway,available,sites
    FROM cmp_local_website_certificate_history
    WHERE $9 IN ('','certificate') AND $10='' AND $11='' AND ($12='' OR source=$12)
        AND (tenant_id,project_id,connector_id)=($1,$2,$3) AND observed_at<=$5
), events AS (
    SELECT e.at,e.source,jsonb_build_array(e.subject,e.context,e.code)::text AS id,
        e.subject,e.context,e.code,e.state
    FROM cmp_local_diagnostic_events e
    WHERE ($9='' OR e.source=$9) AND (e.tenant_id,e.project_id,e.connector_id)=($1,$2,$3)
        AND ($11='' OR (e.source='host' AND e.subject=$11))
        AND e.at BETWEEN $4 AND $5
    UNION ALL
    SELECT c.last_seen_at+interval '90 seconds','connector',jsonb_build_array($3::text,'','offline')::text,
        $3,'','offline','offline'
    FROM cmp_local_connectors c
    WHERE $11='' AND $9 IN ('','connector') AND (c.tenant_id,c.project_id,c.connector_id)=($1,$2,$3)
        AND c.revoked_at IS NULL AND c.last_seen_at+interval '90 seconds'>=$4
        AND c.last_seen_at+interval '90 seconds'<$5
    UNION ALL
    SELECT a.occurred_at,'connector',a.audit_id::text,$3,'',substring(a.action FROM 17),''
    FROM cmp_project_audit a
    WHERE $11='' AND $9 IN ('','connector') AND (a.tenant_id,a.project_id,a.subject_id)=($1,$2,$3)
        AND a.resource_kind='local_connector' AND a.action IN ('local_connector_registered','local_connector_revoked')
        AND a.occurred_at BETWEEN $4 AND $5
    UNION ALL
    SELECT a.occurred_at,'operation',a.audit_id::text,a.subject_id,COALESCE(o.plan->>'kind',''),
        substring(a.action FROM 17),''
    FROM cmp_project_audit a
    LEFT JOIN cmp_local_operations o ON (o.tenant_id,o.project_id,o.connector_id,o.operation_id)
        =(a.tenant_id,a.project_id,a.local_connector_id,a.subject_id)
    WHERE $9 IN ('','operation') AND (a.tenant_id,a.project_id,a.local_connector_id)=($1,$2,$3)
        AND ($11='' OR (o.plan->>'resource'=$11 AND o.plan->>'kind' IN ('site-systemd','site-process','site-mount')))
        AND a.resource_kind='local_operation'
        AND a.action IN ('local_operation_requested','local_operation_approved','local_operation_claimed',
            'local_operation_write_authorized','local_operation_succeeded','local_operation_rejected',
            'local_operation_uncertain','local_operation_cancelled','local_operation_abandoned')
        AND a.occurred_at BETWEEN $4 AND $5
    UNION ALL
    SELECT phase.at,'operation',jsonb_build_array(o.operation_id,phase.code)::text,o.operation_id,
        COALESCE(o.plan->>'kind',''),phase.code,''
    FROM cmp_local_operations o
    CROSS JOIN LATERAL (VALUES (o.created_at,'requested'),(o.dispatch_at,'write_authorized')) phase(at,code)
    WHERE $9 IN ('','operation') AND (o.tenant_id,o.project_id,o.connector_id)=($1,$2,$3)
        AND ($11='' OR (o.plan->>'resource'=$11 AND o.plan->>'kind' IN ('site-systemd','site-process','site-mount')))
        AND phase.at BETWEEN $4 AND $5 AND NOT EXISTS (
            SELECT 1 FROM cmp_project_audit a
            WHERE (a.tenant_id,a.project_id,a.local_connector_id,a.subject_id)=($1,$2,$3,o.operation_id)
                AND a.resource_kind='local_operation' AND a.action='local_operation_'||phase.code
        )
    UNION ALL
    SELECT e.at,'container',jsonb_build_array(e.engine,e.container_id,e.code)::text,
        e.container_id,e.engine,e.code,''
    FROM cmp_container_monitor_events e
    WHERE $11='' AND $9 IN ('','container') AND (e.tenant_id,e.project_id,e.connector_id)=($1,$2,$3)
        AND e.at BETWEEN $4 AND $5
    UNION ALL
    SELECT e.seen_at,'pod',jsonb_build_array(s.cluster_id,s.namespace,e.event_uid)::text,
        e.pod_uid,s.cluster_id||'/'||s.namespace,e.body->>'reason',e.body->>'type'
    FROM pod_scopes s JOIN cmp_pod_monitor_events e USING (cluster_id,namespace)
    WHERE $11='' AND $9 IN ('','pod') AND (e.tenant_id,e.project_id)=($1,$2) AND e.seen_at BETWEEN $4 AND $5
    UNION ALL
    SELECT c.observed_at,'certificate',jsonb_build_array(c.source,site->>'domain')::text,
        c.source,COALESCE(site->>'domain',''),
        CASE WHEN NOT c.available THEN 'certificate_unavailable'
             WHEN site IS NULL THEN 'certificate_empty'
             WHEN previous.fingerprint <> site->>'certificate_sha256' THEN 'certificate_changed'
             ELSE 'certificate_observed' END,
        COALESCE(site->>'tls','')
    FROM certificate_samples c
    LEFT JOIN LATERAL jsonb_array_elements(c.sites) AS current_site(site) ON true
    -- 跳过失联和握手失败。网关切换或域名移除时终止指纹比较。
    LEFT JOIN LATERAL (
        SELECT CASE WHEN h.gateway=c.gateway THEN old_site->>'certificate_sha256' END AS fingerprint
        FROM cmp_local_website_certificate_history h
        LEFT JOIN LATERAL jsonb_array_elements(h.sites) AS prior(old_site)
            ON old_site->>'domain'=site->>'domain'
        WHERE (h.tenant_id,h.project_id,h.connector_id,h.source)=($1,$2,$3,c.source)
            AND h.available AND h.observed_at<c.observed_at AND site ? 'certificate_sha256'
            AND (h.gateway<>c.gateway OR old_site IS NULL OR old_site ? 'certificate_sha256')
        ORDER BY h.observed_at DESC LIMIT 1
    ) previous ON true
    WHERE c.observed_at>=$4
    UNION ALL
    SELECT phase.at,'alert',jsonb_build_array(a.alert_id,phase.code)::text,
        a.subject_id,a.rule,phase.code,
        CASE WHEN phase.code='opened' AND a.rule IN ('local_mysql_binlog_archive_unhealthy','local_postgres_wal_archive_unhealthy')
             THEN a.source_status ELSE phase.state END
    FROM cmp_project_alerts a
    CROSS JOIN LATERAL (VALUES
        (a.opened_at,'opened',''),
        (a.acknowledged_at,'acknowledged',''),
        (a.resolved_at,'resolved',COALESCE(a.resolution_reason,''))
    ) phase(at,code,state)
    WHERE $9 IN ('','alert') AND (a.tenant_id,a.project_id)=($1,$2)
        AND ($11='' OR (a.rule IN ('linux_host_threshold','linux_host_detail_threshold','linux_host_pressure_threshold')
            AND split_part(a.subject_id,'/',2)=$11))
        AND (a.opened_at BETWEEN $4 AND $5 OR a.acknowledged_at BETWEEN $4 AND $5 OR a.resolved_at BETWEEN $4 AND $5)
        AND phase.at BETWEEN $4 AND $5
        AND (
            (a.rule IN ('docker_container_unhealthy','containerd_container_unhealthy','podman_container_unhealthy','container_group_threshold','firewall_scan_detected',
                'website_traffic_threshold','website_tls_health','linux_host_threshold','linux_host_detail_threshold','linux_host_pressure_threshold','kubernetes_pod_source_stale','container_source_unhealthy','website_traffic_source_unhealthy','local_protection_schedule_unhealthy','local_repository_unhealthy','local_mysql_binlog_archive_unhealthy','local_postgres_wal_archive_unhealthy','local_recovery_objectives_unhealthy','local_recovery_overdue','site_malware_detected','site_malware_unverified') AND split_part(a.subject_id,'/',1)=$3)
            OR (a.rule IN ('local_connector_offline','linux_host_sampling_stale') AND a.subject_id=$3)
            OR (a.rule IN ('kubernetes_pod_unhealthy','kubernetes_pod_namespace_threshold') AND EXISTS (
                SELECT 1 FROM pod_scopes s
                WHERE (s.cluster_id,s.namespace)=(split_part(a.subject_id,'/',1),split_part(a.subject_id,'/',2))
            ))
        )
)
SELECT at,source,id,subject,context,code,state
FROM events
WHERE ($6::timestamptz IS NULL OR (at,source COLLATE "C",id COLLATE "C")<($6,$7::text,$8::text))
    AND ($14='' OR (source='archive' AND context||'/'||subject=$14)
        OR (source='alert' AND subject=$3||'/'||split_part($14,'/',2)
            AND context=CASE split_part($14,'/',1)
                WHEN 'mysql-binlog-archive' THEN 'local_mysql_binlog_archive_unhealthy'
                WHEN 'postgres-wal-archive' THEN 'local_postgres_wal_archive_unhealthy'
            END))
    AND ($13='' OR (source='protection' AND subject=$13)
        OR (source='alert' AND context IN ('local_protection_schedule_unhealthy','local_repository_unhealthy')
            AND split_part(subject,'/',2)=$13))
    AND ($12='' OR (source='certificate' AND subject=$12)
        OR (source='alert' AND context='website_tls_health' AND split_part(subject,'/',2)=$12))
    AND ($10='' OR (source='website' AND subject=$10)
        OR (source='alert' AND context IN ('website_traffic_threshold','website_traffic_source_unhealthy')
            AND split_part(subject,'/',2)=$10))
ORDER BY at DESC,source COLLATE "C" DESC,id COLLATE "C" DESC
LIMIT 51;
