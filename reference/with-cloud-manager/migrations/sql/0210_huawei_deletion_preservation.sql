SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_deletion_preservation
    DROP CONSTRAINT cmp_instance_deletion_preservation_disk_ids_check,
    ADD CONSTRAINT cmp_instance_deletion_preservation_disk_ids_check
    CHECK (CASE WHEN jsonb_typeof(disk_ids)='array' THEN jsonb_array_length(disk_ids)<=100 ELSE false END);

CREATE OR REPLACE FUNCTION cmp_require_deletion_preservation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status='succeeded' AND EXISTS (SELECT FROM cmp_instance_deletion_preservation
        WHERE operation_id=NEW.operation_id AND complete_rounds<2) THEN
        RETURN NULL;
    END IF;
    IF (NEW.status='applying' OR NEW.outcome_reason IS DISTINCT FROM 'manual_review')
        AND EXISTS (SELECT FROM cmp_cloud_accounts
            WHERE (tenant_id,account_id)=(NEW.tenant_id,NEW.account_id) AND provider='huawei-ecs')
        AND NOT EXISTS (SELECT FROM cmp_instance_deletion_preservation WHERE operation_id=NEW.operation_id) THEN
        RETURN NULL;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_instance_deletion_preservation_dispatch_guard
    BEFORE UPDATE OF status ON cmp_instance_operations FOR EACH ROW
    WHEN (NEW.action='delete' AND NEW.status='applying' AND OLD.status IS DISTINCT FROM NEW.status)
    EXECUTE FUNCTION cmp_require_deletion_preservation();

CREATE OR REPLACE VIEW cmp_operation_queue_snapshot AS
SELECT q.tenant_id,q.project_id,q.account_id,q.region,q.provider,
    q.available_at,q.created_at,q.lease_until,q.state,q.operation_id,
    CASE WHEN q.state='anomaly' THEN 'anomaly'
        WHEN timing.overdue THEN 'overdue_recovery' END AS issue,
    CASE WHEN q.state='anomaly' THEN CASE q.task_status
                WHEN 'dead' THEN 'dead_letter'
                WHEN 'done' THEN 'finished_task'
                ELSE CASE WHEN q.task_status IS NULL THEN 'missing_task' ELSE 'expired_task' END END
        WHEN timing.overdue THEN 'lease_recovery_overdue' END AS issue_reason
FROM (
    SELECT o.tenant_id,o.project_id,o.account_id,o.region,a.provider,
        GREATEST(t.available_at,account_wait.retry_at) AS available_at,t.created_at,t.lease_until,
        CASE WHEN o.status IN ('awaiting_approval','needs_review') THEN o.status
            WHEN t.status='leased' AND t.lease_until>=statement_timestamp() THEN 'leased'
            WHEN t.status IS NULL OR t.status NOT IN ('queued','leased') OR t.expires_at<=statement_timestamp() THEN 'anomaly'
            WHEN GREATEST(t.available_at,account_wait.retry_at)>statement_timestamp() THEN 'deferred'
            WHEN t.status='leased' THEN 'recoverable'
            ELSE 'ready' END AS state,
        o.operation_id,t.status AS task_status
    FROM cmp_instance_operations AS o
    JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
    LEFT JOIN cmp_operation_tasks AS t ON (t.tenant_id,t.id)=(o.tenant_id,o.operation_id)
        AND t.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.instance.deletion-observation.v1','cmp.instance.volume-observation.v1','cmp.instance.alibaba-deletion-observation.v1','cmp.instance.tencent-retirement-observation.v1','cmp.instance.huawei-deletion-observation.v1')
    LEFT JOIN LATERAL (
        SELECT max(retry_at) AS retry_at FROM cmp_operation_account_wait WHERE task_id=o.operation_id
    ) AS account_wait ON true
    WHERE o.status IN ('awaiting_approval','queued','applying','observing','needs_review')
) AS q
CROSS JOIN LATERAL (
    SELECT q.state='recoverable'
        AND GREATEST(q.available_at,q.created_at,q.lease_until)<=statement_timestamp()-interval '2 minutes' AS overdue
) AS timing;
