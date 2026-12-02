SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_cache_backup_intents
    DROP CONSTRAINT cmp_cache_backup_intents_provider_check,
    DROP CONSTRAINT cmp_cache_backup_intents_provider_backup_id_check,
    ADD COLUMN provider_variant text NOT NULL DEFAULT '',
    ADD COLUMN provider_job_ids text[] NOT NULL DEFAULT '{}',
    ADD COLUMN backup_file_ids text[] NOT NULL DEFAULT '{}',
    ADD CONSTRAINT cmp_cache_backup_intents_provider_check CHECK (
        provider IN ('huawei-ecs','tencent-cvm','alibaba-ecs')
    ) NOT VALID,
    ADD CONSTRAINT cmp_cache_backup_intents_provider_backup_id_check CHECK (
        (provider='huawei-ecs' AND backup_id ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$')
        OR (provider='tencent-cvm' AND backup_id ~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$')
        OR (provider='alibaba-ecs' AND backup_id ~ '^([1-9][0-9]{0,19}|cb-[A-Za-z0-9_-]{1,125})$')
    ) NOT VALID,
    ADD CONSTRAINT cmp_cache_backup_intents_job_evidence_check CHECK (
        (provider_variant='' AND cardinality(provider_job_ids)=0 AND cardinality(backup_file_ids)=0)
        OR (provider='alibaba-ecs' AND provider_variant IN ('Ecs/cluster','Machine/cluster',
            'Ecs/standard','Machine/standard','Ecs/rwsplit','Machine/rwsplit')
            AND cardinality(provider_job_ids) BETWEEN 1 AND 256 AND cardinality(backup_file_ids)<=5000
            AND array_position(provider_job_ids,NULL) IS NULL AND array_position(backup_file_ids,NULL) IS NULL
            AND array_to_string(provider_job_ids,',') ~ '^[1-9][0-9]{0,19}(,[1-9][0-9]{0,19})*$'
            AND (cardinality(backup_file_ids)=0 OR array_to_string(backup_file_ids,',') ~ '^[1-9][0-9]{0,19}(,[1-9][0-9]{0,19})*$'))
    ) NOT VALID;

CREATE OR REPLACE FUNCTION cmp_guard_cache_backup_task_topic() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    vendor text;
BEGIN
    SELECT i.provider INTO vendor FROM cmp_cache_backup_intents AS i
    WHERE i.operation_id=NEW.id;
    IF (vendor='tencent-cvm' AND NEW.topic<>'cmp.cache-backup.tencent.v1')
       OR (vendor='alibaba-ecs' AND NEW.topic<>'cmp.cache-backup.alibaba.v1')
       OR (vendor='huawei-ecs' AND NEW.topic<>'cmp.cache-backup.v1')
       OR (vendor IS NULL AND NEW.topic IN ('cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1')) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='cache backup task topic does not match its intent';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION cmp_record_operation_first_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.first_lease_at IS NULL AND OLD.status = 'queued' AND OLD.attempts = 0
       AND NEW.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1')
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
        AND t.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.instance.deletion-observation.v1','cmp.instance.volume-observation.v1','cmp.instance.alibaba-deletion-observation.v1','cmp.instance.tencent-retirement-observation.v1','cmp.instance.huawei-deletion-observation.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1')
    LEFT JOIN LATERAL (
        SELECT max(retry_at) AS retry_at FROM cmp_operation_account_wait WHERE task_id=o.operation_id
    ) AS account_wait ON true
    WHERE o.status IN ('awaiting_approval','queued','applying','observing','needs_review')
) AS q
CROSS JOIN LATERAL (
    SELECT q.state='recoverable'
        AND GREATEST(q.available_at,q.created_at,q.lease_until)<=statement_timestamp()-interval '2 minutes' AS overdue
) AS timing;
