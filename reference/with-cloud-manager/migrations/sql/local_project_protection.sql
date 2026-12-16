SELECT transaction_timestamp(), b.operation_id, b.status, b.created_at,
    (SELECT alert_id::text FROM cmp_project_alerts
     WHERE (tenant_id,project_id)=($1,$2) AND resolved_at IS NULL
       AND rule='local_recovery_objectives_unhealthy'
       AND subject_id=$3||'/site-project-data-restore/'||$4),
    (SELECT alert_id::text FROM cmp_project_alerts
     WHERE (tenant_id,project_id)=($1,$2) AND resolved_at IS NULL
       AND rule='local_recovery_overdue'
       AND subject_id=$3||'/site-project-data-restore/'||$4)
FROM (SELECT 1) AS anchor
LEFT JOIN LATERAL (
    SELECT operation_id,status,created_at FROM cmp_local_operations
    WHERE (tenant_id,project_id,connector_id)=($1,$2,$3)
      AND plan->>'kind'='site-project-release' AND plan->>'action'='backup-data'
      AND (plan->>'target') COLLATE "C"=$4
    ORDER BY created_at DESC,operation_id COLLATE "C" DESC LIMIT 1
) b ON true;
