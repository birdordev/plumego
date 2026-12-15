SET LOCAL lock_timeout = '2s';

-- 隔离恢复与其他项目发布操作共用操作表，恢复台账只索引恢复动作。
CREATE INDEX cmp_local_operations_project_data_restore_ledger
    ON cmp_local_operations (tenant_id, project_id, created_at DESC, connector_id COLLATE "C" DESC, operation_id COLLATE "C" DESC)
    WHERE plan->>'kind'='site-project-release' AND plan->>'action'='restore-data';
