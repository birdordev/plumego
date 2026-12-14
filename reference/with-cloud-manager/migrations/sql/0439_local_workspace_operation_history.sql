SET LOCAL lock_timeout = '2s';

CREATE INDEX cmp_local_operations_workspace_history
    ON cmp_local_operations (tenant_id, project_id, connector_id, (plan->>'target'),
                             created_at DESC, operation_id COLLATE "C" DESC)
    WHERE plan->>'kind' IN ('workspace-text-edit', 'workspace-recycle', 'workspace-blob-upload',
                            'workspace-copy', 'workspace-move', 'workspace-archive');
