WITH page AS MATERIALIZED (
    SELECT connector_id,operation_id,status,created_at,approved_until,plan,receipt,evidence.proof
    FROM cmp_local_operations
    CROSS JOIN LATERAL (VALUES (
        receipt -> CASE plan->>'kind'
            WHEN 'site-recovery-drill' THEN 'recovery'
            WHEN 'site-pvc-recovery' THEN 'pvc_recovery'
            WHEN 'site-postgres-pitr' THEN 'postgres_pitr'
            WHEN 'site-mysql-pitr' THEN 'mysql_pitr'
            WHEN 'site-clickhouse-keeper' THEN 'clickhouse_keeper'
            WHEN 'site-clickhouse-restore' THEN 'clickhouse_restore'
            WHEN 'site-cache-aof-restore' THEN 'cache_aof_restore'
            WHEN 'site-project-release' THEN 'project_data_restore'
        END
    )) AS evidence(proof)
    WHERE (tenant_id,project_id)=($1,$2)
        AND (plan->>'kind' IN ('site-recovery-drill','site-pvc-recovery','site-postgres-pitr','site-mysql-pitr',
            'site-clickhouse-keeper','site-clickhouse-restore','site-cache-aof-restore',
            'site-postgres-restore','site-postgres-stream-restore','site-mysql-restore')
            OR (plan->>'kind'='site-project-release' AND plan->>'action'='restore-data'))
        AND ($3='' OR connector_id=$3)
        AND ($4='' OR CASE WHEN plan->>'kind'='site-project-release' THEN 'site-project-data-restore' ELSE plan->>'kind' END=$4)
        AND ($5='' OR status=$5)
        AND ($10::timestamptz IS NULL OR created_at >= $10)
        AND ($11::timestamptz IS NULL OR created_at < $11)
        AND ($6::timestamptz IS NULL OR (created_at,connector_id COLLATE "C",operation_id COLLATE "C")<($6,$7::text,$8::text))
        AND ($9='' OR CASE
            WHEN plan->>'kind' IN ('site-postgres-restore','site-postgres-stream-restore','site-mysql-restore')
                THEN 'unbudgeted'
            WHEN CASE WHEN plan->>'kind'='site-project-release'
                THEN (NULLIF(plan->>'manifest','')::jsonb #>> '{data_restore,objectives,max_rto_ms}') IS NULL
                ELSE false END
                THEN 'unbudgeted'
            WHEN jsonb_typeof(evidence.proof)='object' AND status='succeeded'
                AND receipt->>'state' IN ('restored','data_restored') THEN 'met'
            WHEN jsonb_typeof(evidence.proof)='object' AND status='rejected'
                AND receipt->>'state'='recovery_objectives_missed' THEN 'missed'
            WHEN status IN ('requested','approved','claimed','uncertain') THEN 'pending'
            ELSE 'unmeasured'
        END=$9)
    ORDER BY created_at DESC,connector_id COLLATE "C" DESC,operation_id COLLATE "C" DESC
    LIMIT 51
)
SELECT connector_id,operation_id,
    CASE WHEN plan->>'kind'='site-project-release' THEN 'site-project-data-restore' ELSE plan->>'kind' END,
    plan->>'target',status,created_at,
    CASE WHEN status='approved' THEN approved_until END,COALESCE(receipt->>'state',''),
    COALESCE(plan->>'manifest',''),plan->>'sha256',proof
FROM page
ORDER BY created_at DESC,connector_id COLLATE "C" DESC,operation_id COLLATE "C" DESC;
