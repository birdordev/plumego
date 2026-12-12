SET LOCAL lock_timeout = '2s';

CREATE INDEX cmp_local_native_project_history
    ON cmp_local_operations
    (tenant_id, project_id, connector_id, (plan->>'target') COLLATE "C", created_at DESC, operation_id COLLATE "C" DESC)
    WHERE plan->>'kind' = 'site-project-release';
