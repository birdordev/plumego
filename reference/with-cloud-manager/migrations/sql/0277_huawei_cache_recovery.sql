SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_cache_rename_reservations
    DROP CONSTRAINT cmp_cache_rename_reservations_pkey,
    ADD PRIMARY KEY (operation_id,external_id);

CREATE OR REPLACE FUNCTION cmp_update_cache_rename_reservation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status IN ('awaiting_approval','queued','applying','observing','needs_review') THEN
        INSERT INTO cmp_cache_rename_reservations(operation_id,scope_id,external_id)
        VALUES (NEW.operation_id,NEW.scope_id,NEW.external_id)
        ON CONFLICT (operation_id,external_id) DO NOTHING;
    ELSE
        DELETE FROM cmp_cache_rename_reservations WHERE operation_id=NEW.operation_id;
    END IF;
    RETURN NEW;
END;
$$;

ALTER TABLE cmp_cache_recovery_intents
    ADD COLUMN destination_id text NOT NULL DEFAULT '',
    ADD COLUMN destination_scope_id bigint REFERENCES cmp_inventory_scopes,
    ADD COLUMN destination_consumed boolean NOT NULL DEFAULT false,
    DROP CONSTRAINT cmp_cache_recovery_provider_resource_id,
    ADD CONSTRAINT cmp_cache_recovery_destination CHECK (
        (destination_id='' AND destination_scope_id IS NULL AND NOT destination_consumed) OR
        (destination_id ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' AND destination_scope_id IS NOT NULL
            AND destination_id=spec->>'destination_id' AND group_revision=0)
    ) NOT VALID,
    ADD CONSTRAINT cmp_cache_recovery_provider_resource_id CHECK (
        provider_resource_id='' OR
        (destination_id<>'' AND destination_consumed AND provider_resource_id=destination_id) OR
        (destination_id='' AND group_revision>0 AND provider_resource_id ~ '^crs-[A-Za-z0-9_-]+$') OR
        (destination_id='' AND group_revision=0 AND provider_resource_id ~ '^r-[A-Za-z0-9_-]+$')
    ) NOT VALID;

CREATE UNIQUE INDEX cmp_cache_recovery_destination_single_use
    ON cmp_cache_recovery_intents(destination_scope_id,destination_id) WHERE destination_consumed;

CREATE OR REPLACE FUNCTION cmp_guard_cache_recovery_task() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    expected_topic text;
BEGIN
    SELECT CASE a.provider
        WHEN 'tencent-cvm' THEN 'cmp.cache-recovery.tencent.v1'
        WHEN 'alibaba-ecs' THEN 'cmp.cache-recovery.alibaba.v1'
        WHEN 'huawei-ecs' THEN 'cmp.cache-recovery.huawei.v1'
    END INTO expected_topic
    FROM cmp_cache_recovery_intents AS i
    JOIN cmp_instance_operations AS o USING (operation_id)
    JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
    WHERE (o.tenant_id,o.operation_id)=(NEW.tenant_id,NEW.id);

    IF (expected_topic IS NOT NULL AND NEW.topic<>expected_topic) OR
       (expected_topic IS NULL AND NEW.topic IN ('cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1')) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='cache recovery task topic does not match its intent';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION cmp_record_operation_first_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.first_lease_at IS NULL AND OLD.status = 'queued' AND OLD.attempts = 0
       AND NEW.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1','cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1')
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
        AND t.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.instance.deletion-observation.v1','cmp.instance.volume-observation.v1','cmp.instance.alibaba-deletion-observation.v1','cmp.instance.tencent-retirement-observation.v1','cmp.instance.huawei-deletion-observation.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1','cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1')
    LEFT JOIN LATERAL (
        SELECT max(retry_at) AS retry_at FROM cmp_operation_account_wait WHERE task_id=o.operation_id
    ) AS account_wait ON true
    WHERE o.status IN ('awaiting_approval','queued','applying','observing','needs_review')
) AS q
CROSS JOIN LATERAL (
    SELECT q.state='recoverable'
        AND GREATEST(q.available_at,q.created_at,q.lease_until)<=statement_timestamp()-interval '2 minutes' AS overdue
) AS timing;
