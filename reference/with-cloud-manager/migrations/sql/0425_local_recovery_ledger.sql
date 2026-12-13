SET LOCAL lock_timeout = '2s';

CREATE INDEX cmp_local_operations_recovery_ledger
    ON cmp_local_operations (tenant_id,project_id,created_at DESC,connector_id COLLATE "C" DESC,operation_id COLLATE "C" DESC)
    WHERE plan->>'kind' IN ('site-recovery-drill','site-pvc-recovery','site-postgres-pitr','site-mysql-pitr',
        'site-clickhouse-keeper','site-clickhouse-restore','site-cache-aof-restore',
        'site-postgres-restore','site-postgres-stream-restore','site-mysql-restore');
