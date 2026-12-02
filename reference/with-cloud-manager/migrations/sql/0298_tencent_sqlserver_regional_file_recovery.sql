SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_database_recovery_intents DROP CONSTRAINT cmp_database_recovery_regional_choice;

ALTER TABLE cmp_database_recovery_intents ADD CONSTRAINT cmp_database_recovery_regional_choice CHECK (
    CASE WHEN spec ? 'destination_region' THEN
        jsonb_typeof(spec->'destination_region') = 'string'
        AND COALESCE(spec->>'destination_region' ~ '^[a-z][a-z0-9]*(-[a-z0-9]+){1,6}$',false)
        AND length(spec->>'destination_region') <= 63
        AND spec->>'engine' IS NOT DISTINCT FROM 'sqlserver'
        AND COALESCE(spec->>'source_id' ~ '^mssql-[a-z0-9]{1,122}$',false)
        AND COALESCE(spec->>'destination_id' ~ '^mssql-[a-z0-9]{1,122}$',false)
        AND CASE WHEN spec ? 'backup_file_id' THEN NOT spec ? 'restore_time' AND COALESCE(spec->>'backup_id' ~ '^group-[A-Za-z0-9][A-Za-z0-9_-]{0,122}$',false)
            WHEN spec ? 'restore_time' THEN NOT spec ? 'backup_id' AND jsonb_typeof(spec->'restore_time')='string'
            ELSE COALESCE(spec->>'backup_id' ~ '^[1-9][0-9]{0,18}$',false) END
    ELSE true END
);

CREATE OR REPLACE FUNCTION cmp_guard_database_recovery_backup_task() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    expected_topic text;
BEGIN
    SELECT CASE WHEN i.spec->>'engine'='postgresql' AND o.external_id ~ '^postgres-[a-z0-9]{1,119}$'
        THEN 'cmp.database-recovery.tencent-postgresql.v1'
        WHEN i.spec->>'engine'='postgresql' AND o.external_id ~ '^pgm-[a-z0-9]{1,123}$'
        THEN 'cmp.database-recovery.alibaba-postgresql.v1'
        WHEN i.spec->>'engine'='sqlserver' AND o.external_id ~ '^rm-[a-z0-9]{1,124}$'
        THEN 'cmp.database-recovery.alibaba-sqlserver.v1'
        WHEN i.spec->>'engine'='sqlserver' AND o.external_id ~ '^mssql-[a-z0-9]{1,122}$'
        THEN CASE WHEN i.spec ? 'destination_region' AND i.spec ? 'backup_file_id' THEN 'cmp.database-recovery.tencent-sqlserver-regional-file.v1'
            WHEN i.spec ? 'destination_region' AND i.spec ? 'restore_time' THEN 'cmp.database-recovery.tencent-sqlserver-regional-point.v1'
            WHEN i.spec ? 'destination_region' THEN 'cmp.database-recovery.tencent-sqlserver-regional.v1'
            WHEN i.spec ? 'backup_file_id' THEN 'cmp.database-recovery.tencent-sqlserver-file.v1'
            WHEN i.spec ? 'database_names' THEN 'cmp.database-recovery.tencent-sqlserver-selected.v1'
            WHEN i.spec ? 'backup_id' THEN 'cmp.database-recovery.tencent-sqlserver.v1' ELSE 'cmp.database-recovery.tencent-sqlserver-point.v1' END
        WHEN i.spec->>'engine' IN ('postgresql','sqlserver') THEN 'cmp.database-recovery.huawei.v1'
        WHEN i.spec ? 'backup_id' THEN 'cmp.database-recovery.backup.v1'
        ELSE 'cmp.instance.v1' END
    INTO expected_topic
    FROM cmp_instance_operations AS o JOIN cmp_database_recovery_intents AS i USING (operation_id)
    WHERE (o.tenant_id,o.operation_id,o.action)=(NEW.tenant_id,NEW.id,'recover-database-instance');
    IF (expected_topic IS NOT NULL OR NEW.topic IN ('cmp.database-recovery.backup.v1','cmp.database-recovery.huawei.v1','cmp.database-recovery.tencent-postgresql.v1','cmp.database-recovery.alibaba-postgresql.v1','cmp.database-recovery.alibaba-sqlserver.v1','cmp.database-recovery.tencent-sqlserver.v1','cmp.database-recovery.tencent-sqlserver-point.v1','cmp.database-recovery.tencent-sqlserver-selected.v1','cmp.database-recovery.tencent-sqlserver-file.v1','cmp.database-recovery.tencent-sqlserver-regional.v1','cmp.database-recovery.tencent-sqlserver-regional-point.v1','cmp.database-recovery.tencent-sqlserver-regional-file.v1'))
        AND NEW.topic IS DISTINCT FROM expected_topic THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='database recovery topic does not match its intent';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION cmp_record_operation_first_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.first_lease_at IS NULL AND OLD.status = 'queued' AND OLD.attempts = 0
       AND NEW.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1','cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1','cmp.cache-recovery.alibaba-classic.v1','cmp.cache-recovery.huawei-cluster.v1','cmp.bucket.public-access-block.v1','cmp.database-backup.huawei.v1','cmp.database-backup.alibaba.v1','cmp.database-backup.tencent.v1','cmp.database-backup.rds.v2','cmp.database-recovery.backup.v1','cmp.database-recovery.huawei.v1','cmp.database-recovery.tencent-postgresql.v1','cmp.database-recovery.alibaba-postgresql.v1','cmp.database-recovery.alibaba-sqlserver.v1','cmp.database-recovery.tencent-sqlserver.v1','cmp.database-recovery.tencent-sqlserver-point.v1','cmp.database-recovery.tencent-sqlserver-selected.v1','cmp.database-recovery.tencent-sqlserver-file.v1','cmp.database-recovery.tencent-sqlserver-regional.v1','cmp.database-recovery.tencent-sqlserver-regional-point.v1','cmp.database-recovery.tencent-sqlserver-regional-file.v1')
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
        AND t.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.instance.deletion-observation.v1','cmp.instance.volume-observation.v1','cmp.instance.alibaba-deletion-observation.v1','cmp.instance.tencent-retirement-observation.v1','cmp.instance.huawei-deletion-observation.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1','cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1','cmp.cache-recovery.alibaba-classic.v1','cmp.cache-recovery.huawei-cluster.v1','cmp.bucket.public-access-block.v1','cmp.database-backup.huawei.v1','cmp.database-backup.alibaba.v1','cmp.database-backup.tencent.v1','cmp.database-backup.rds.v2','cmp.database-recovery.backup.v1','cmp.database-recovery.huawei.v1','cmp.database-recovery.tencent-postgresql.v1','cmp.database-recovery.alibaba-postgresql.v1','cmp.database-recovery.alibaba-sqlserver.v1','cmp.database-recovery.tencent-sqlserver.v1','cmp.database-recovery.tencent-sqlserver-point.v1','cmp.database-recovery.tencent-sqlserver-selected.v1','cmp.database-recovery.tencent-sqlserver-file.v1','cmp.database-recovery.tencent-sqlserver-regional.v1','cmp.database-recovery.tencent-sqlserver-regional-point.v1','cmp.database-recovery.tencent-sqlserver-regional-file.v1')
    LEFT JOIN LATERAL (
        SELECT max(retry_at) AS retry_at FROM cmp_operation_account_wait WHERE task_id=o.operation_id
    ) AS account_wait ON true
    WHERE o.status IN ('awaiting_approval','queued','applying','observing','needs_review')
) AS q
CROSS JOIN LATERAL (
    SELECT q.state='recoverable'
        AND GREATEST(q.available_at,q.created_at,q.lease_until)<=statement_timestamp()-interval '2 minutes' AS overdue
) AS timing;
