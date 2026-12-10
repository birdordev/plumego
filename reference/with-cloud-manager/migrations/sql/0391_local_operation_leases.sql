SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_operations
    ADD COLUMN lease_hash text,
    ADD COLUMN run_until timestamptz,
    ADD COLUMN dispatch_at timestamptz,
    ADD COLUMN observe_after timestamptz;

CREATE FUNCTION cmp_local_operation_target(plan jsonb) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT CASE WHEN plan->>'kind' IN ('compose','compose-volume','site-mysql-restore','site-postgres-restore','site-postgres-stream-restore')
        THEN COALESCE(plan->>'target','*') ELSE '*' END
$$;

DROP INDEX cmp_local_operations_single_execution;
CREATE UNIQUE INDEX cmp_local_operations_target_execution
    ON cmp_local_operations (tenant_id,project_id,connector_id,cmp_local_operation_target(plan))
    WHERE status IN ('claimed','uncertain');
