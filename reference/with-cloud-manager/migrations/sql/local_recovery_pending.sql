SELECT connector_id,operation_id,status,created_at,NULL::timestamptz,dispatch_at,plan,NULL::jsonb,NULL::jsonb,false
FROM cmp_local_operations
WHERE (tenant_id,project_id)=($1,$2) AND status IN ('requested','approved','claimed','uncertain')
    AND (plan->>'kind' IN ('site-recovery-drill','site-pvc-recovery','site-postgres-pitr','site-mysql-pitr',
        'site-clickhouse-keeper','site-clickhouse-restore','site-cache-aof-restore')
        OR (plan->>'kind'='site-project-release' AND plan->>'action'='restore-data' AND dispatch_at IS NOT NULL));
