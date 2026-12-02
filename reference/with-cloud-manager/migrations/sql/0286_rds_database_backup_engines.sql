SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_database_backup_intents
    DROP CONSTRAINT cmp_database_backup_provider_evidence,
    ADD CONSTRAINT cmp_database_backup_provider_evidence CHECK (
        (provider='huawei-ecs' AND (engine IN ('mysql','postgresql') OR (engine='sqlserver' AND scope_id IS NOT NULL))
            AND provider_job_id='' AND provider_backup_id='' AND backup_method=''
            AND (backup_id IS NULL OR backup_id ~ '^[a-f0-9]{32}br[0-9]{2}$'))
        OR (provider='alibaba-ecs' AND engine IN ('mysql','postgresql','sqlserver','mariadb') AND scope_id IS NOT NULL
            AND provider_backup_id=''
            AND ((provider_job_id='' AND backup_method='' AND backup_id IS NULL)
                OR (provider_job_id ~ '^[1-9][0-9]{0,19}$'
                    AND (backup_method='Snapshot' OR (engine<>'mariadb' AND backup_method='Physical'))
                    AND (backup_id IS NULL OR backup_id ~ '^[1-9][0-9]{0,19}$'))))
        OR (provider='tencent-cvm' AND engine IN ('mysql','postgresql','sqlserver') AND scope_id IS NOT NULL
            AND ((provider_job_id='' AND provider_backup_id='' AND backup_method='' AND backup_id IS NULL)
                OR (engine='postgresql' AND provider_job_id='' AND backup_method='Physical'
                    AND provider_backup_id ~ '^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$'
                    AND (backup_id IS NULL OR backup_id=provider_backup_id))
                OR (provider_job_id ~ '^[1-9][0-9]{0,19}$' AND provider_backup_id=''
                    AND ((engine='mysql' AND backup_method IN ('Logical','Snapshot')) OR (engine='sqlserver' AND backup_method='Instance'))
                    AND (backup_id IS NULL OR backup_id ~ '^[1-9][0-9]{0,19}$'))))
    ) NOT VALID;

CREATE OR REPLACE FUNCTION cmp_guard_database_backup_task() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE expected text;
BEGIN
    SELECT CASE
        WHEN i.provider IN ('huawei-ecs','alibaba-ecs') AND i.engine='sqlserver'
             OR i.provider='alibaba-ecs' AND i.engine='mariadb' THEN 'cmp.database-backup.rds.v2'
        WHEN i.provider='huawei-ecs' THEN 'cmp.database-backup.huawei.v1'
        WHEN i.provider='alibaba-ecs' THEN 'cmp.database-backup.alibaba.v1'
        WHEN i.provider='tencent-cvm' THEN 'cmp.database-backup.tencent.v1'
        ELSE '' END
    INTO expected
    FROM cmp_instance_operations o LEFT JOIN cmp_database_backup_intents i USING(operation_id)
    WHERE (o.tenant_id,o.operation_id,o.action)=(NEW.tenant_id,NEW.id,'create-database-backup');
    IF (expected IS NOT NULL OR NEW.topic IN ('cmp.database-backup.huawei.v1','cmp.database-backup.alibaba.v1','cmp.database-backup.tencent.v1','cmp.database-backup.rds.v2'))
        AND NEW.topic IS DISTINCT FROM expected THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='database backup task topic does not match its provider and engine';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION cmp_record_operation_first_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.first_lease_at IS NULL AND OLD.status = 'queued' AND OLD.attempts = 0
       AND NEW.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1','cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1','cmp.cache-recovery.alibaba-classic.v1','cmp.cache-recovery.huawei-cluster.v1','cmp.bucket.public-access-block.v1','cmp.database-backup.huawei.v1','cmp.database-backup.alibaba.v1','cmp.database-backup.tencent.v1','cmp.database-backup.rds.v2')
       AND NEW.status = 'leased' AND NEW.attempts = 1
       AND EXISTS (SELECT 1 FROM cmp_instance_operations AS o
                   WHERE (o.operation_id,o.tenant_id)=(NEW.id,NEW.tenant_id) AND o.status='queued') THEN
        NEW.first_lease_at := clock_timestamp();
    END IF;
    RETURN NEW;
END;
$$;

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
        AND t.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.instance.deletion-observation.v1','cmp.instance.volume-observation.v1','cmp.instance.alibaba-deletion-observation.v1','cmp.instance.tencent-retirement-observation.v1','cmp.instance.huawei-deletion-observation.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1','cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1','cmp.cache-recovery.alibaba-classic.v1','cmp.cache-recovery.huawei-cluster.v1','cmp.bucket.public-access-block.v1','cmp.database-backup.huawei.v1','cmp.database-backup.alibaba.v1','cmp.database-backup.tencent.v1','cmp.database-backup.rds.v2')
    LEFT JOIN LATERAL (
        SELECT max(retry_at) AS retry_at FROM cmp_operation_account_wait WHERE task_id=o.operation_id
    ) AS account_wait ON true
    WHERE o.status IN ('awaiting_approval','queued','applying','observing','needs_review')
) AS q
CROSS JOIN LATERAL (
    SELECT q.state='recoverable'
        AND GREATEST(q.available_at,q.created_at,q.lease_until)<=statement_timestamp()-interval '2 minutes' AS overdue
) AS timing;
