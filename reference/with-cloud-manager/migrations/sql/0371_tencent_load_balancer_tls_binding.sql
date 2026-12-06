SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_load_balancer_tls_intents
    DROP CONSTRAINT cmp_load_balancer_tls_intents_product_check,
    DROP CONSTRAINT cmp_load_balancer_tls_intents_listener_id_check,
    DROP CONSTRAINT cmp_load_balancer_tls_intents_current_policy_check,
    DROP CONSTRAINT cmp_load_balancer_tls_intents_check,
    ADD COLUMN tls_protocols text NOT NULL DEFAULT '',
    ADD COLUMN tls_ciphers text NOT NULL DEFAULT '',
    ADD CONSTRAINT cmp_load_balancer_tls_intents_product_binding_check CHECK (
        (product IN ('alibaba-alb','alibaba-nlb','huawei-elb')
         AND length(listener_id) BETWEEN 1 AND 256
         AND current_policy ~ '^[A-Za-z0-9_.-]{1,128}$'
         AND policy ~ '^[A-Za-z0-9_.-]{1,128}$'
         AND tls_protocols='' AND tls_ciphers='')
        OR (product='tencent-clb' AND listener_id=''
         AND ((current_policy='' AND policy ~ '^pz-[A-Za-z0-9_-]{1,125}$')
           OR (policy='' AND current_policy ~ '^pz-[A-Za-z0-9_-]{1,125}$'))
         AND length(tls_protocols)<=128 AND length(tls_ciphers)<=1024
         AND (tls_protocols<>'' OR tls_ciphers<>''))
    ) NOT VALID,
    ADD CONSTRAINT cmp_load_balancer_tls_policy_distinct CHECK (current_policy<>policy) NOT VALID;

CREATE OR REPLACE FUNCTION cmp_guard_load_balancer_tls_policy_task() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    expected text;
BEGIN
    SELECT CASE i.product
        WHEN 'tencent-clb' THEN 'cmp.load-balancer.tencent-tls-binding.v1'
        WHEN 'huawei-elb' THEN 'cmp.load-balancer.huawei-tls-policy.v1'
        WHEN 'alibaba-alb' THEN 'cmp.load-balancer.tls-policy.v1'
        WHEN 'alibaba-nlb' THEN 'cmp.load-balancer.tls-policy.v1'
    END INTO expected
    FROM cmp_instance_operations AS o LEFT JOIN cmp_load_balancer_tls_intents AS i USING (operation_id)
    WHERE (o.tenant_id,o.operation_id,o.action)=(NEW.tenant_id,NEW.id,'set-load-balancer-tls-policy');
    IF FOUND THEN
        IF expected IS NULL OR NEW.topic IS DISTINCT FROM expected THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='TLS policy task topic does not match its operation';
        END IF;
    ELSIF NEW.topic IN ('cmp.load-balancer.tls-policy.v1','cmp.load-balancer.huawei-tls-policy.v1','cmp.load-balancer.tencent-tls-binding.v1') THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='TLS policy task requires a matching operation';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION cmp_record_operation_first_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.first_lease_at IS NULL AND OLD.status = 'queued' AND OLD.attempts = 0
       AND NEW.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.dns.caa.v1','cmp.network.security-rule-ipv6.v1','cmp.load-balancer.tls-policy.v1','cmp.load-balancer.huawei-tls-policy.v1','cmp.load-balancer.tencent-tls-binding.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1','cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1','cmp.cache-recovery.alibaba-classic.v1','cmp.cache-recovery.huawei-cluster.v1','cmp.bucket.public-access-block.v1','cmp.database-backup.huawei.v1','cmp.database-backup.alibaba.v1','cmp.database-backup.tencent.v1','cmp.database-backup.rds.v2','cmp.database-recovery.backup.v1','cmp.database-recovery.huawei.v1','cmp.database-recovery.tencent-postgresql.v1','cmp.database-recovery.alibaba-postgresql.v1','cmp.database-recovery.alibaba-sqlserver.v1','cmp.database-recovery.tencent-sqlserver.v1','cmp.database-recovery.tencent-sqlserver-point.v1','cmp.database-recovery.tencent-sqlserver-selected.v1','cmp.database-recovery.tencent-sqlserver-file.v1','cmp.database-recovery.tencent-sqlserver-regional.v1','cmp.database-recovery.tencent-sqlserver-regional-point.v1','cmp.database-recovery.tencent-sqlserver-regional-file.v1','cmp.kubernetes.workload-restart.v1','cmp.kubernetes.node-scheduling.v1','cmp.kubernetes.node-drain.v1','cmp.kubernetes.cronjob-suspension.v1')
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
        AND t.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.instance.deletion-observation.v1','cmp.instance.volume-observation.v1','cmp.instance.alibaba-deletion-observation.v1','cmp.instance.tencent-retirement-observation.v1','cmp.instance.huawei-deletion-observation.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.dns.caa.v1','cmp.network.security-rule-ipv6.v1','cmp.load-balancer.tls-policy.v1','cmp.load-balancer.huawei-tls-policy.v1','cmp.load-balancer.tencent-tls-binding.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1','cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1','cmp.cache-recovery.alibaba-classic.v1','cmp.cache-recovery.huawei-cluster.v1','cmp.bucket.public-access-block.v1','cmp.database-backup.huawei.v1','cmp.database-backup.alibaba.v1','cmp.database-backup.tencent.v1','cmp.database-backup.rds.v2','cmp.database-recovery.backup.v1','cmp.database-recovery.huawei.v1','cmp.database-recovery.tencent-postgresql.v1','cmp.database-recovery.alibaba-postgresql.v1','cmp.database-recovery.alibaba-sqlserver.v1','cmp.database-recovery.tencent-sqlserver.v1','cmp.database-recovery.tencent-sqlserver-point.v1','cmp.database-recovery.tencent-sqlserver-selected.v1','cmp.database-recovery.tencent-sqlserver-file.v1','cmp.database-recovery.tencent-sqlserver-regional.v1','cmp.database-recovery.tencent-sqlserver-regional-point.v1','cmp.database-recovery.tencent-sqlserver-regional-file.v1','cmp.kubernetes.workload-restart.v1','cmp.kubernetes.node-scheduling.v1','cmp.kubernetes.node-drain.v1','cmp.kubernetes.cronjob-suspension.v1')
    LEFT JOIN LATERAL (
        SELECT max(retry_at) AS retry_at FROM cmp_operation_account_wait WHERE task_id=o.operation_id
    ) AS account_wait ON true
    WHERE o.status IN ('awaiting_approval','queued','applying','observing','needs_review')
) AS q
CROSS JOIN LATERAL (
    SELECT q.state='recoverable'
        AND GREATEST(q.available_at,q.created_at,q.lease_until)<=statement_timestamp()-interval '2 minutes' AS overdue
) AS timing;
