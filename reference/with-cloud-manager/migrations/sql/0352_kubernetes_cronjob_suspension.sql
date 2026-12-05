SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_operations
    DROP CONSTRAINT cmp_operation_kind_action,
    ADD CONSTRAINT cmp_operation_kind_action CHECK (
        (resource_kind='bare-metal' AND action IN ('power-on-bare-metal','shutdown-bare-metal','stage-bare-metal-pxe','cancel-bare-metal-pxe'))
        OR (resource_kind='instance' AND action IN ('start','stop','reboot','delete','create','attach-volume','detach-volume','retire-instance','resize-instance'))
        OR (resource_kind='object-bucket' AND action IN ('set-bucket-versioning','enable-bucket-encryption','enable-bucket-public-access-block'))
        OR (resource_kind='network' AND action IN ('create-network','delete-network'))
        OR (resource_kind='subnet' AND action IN ('create-subnet','delete-subnet'))
        OR (resource_kind='security-group' AND action IN ('create-security-group','delete-security-group'))
        OR (resource_kind='security-group-rule' AND action IN ('create-security-group-rule','revoke-security-group-rule'))
        OR (resource_kind='elastic-ip' AND action IN ('create-elastic-ip','release-elastic-ip','bind-elastic-ip','unbind-elastic-ip'))
        OR (resource_kind='snapshot' AND action IN ('create-snapshot','delete-snapshot','rollback-snapshot'))
        OR (resource_kind='image' AND action IN ('create-image','copy-image','delete-image'))
        OR (resource_kind='volume' AND action IN ('restore-snapshot','resize-volume','create-volume','release-volume'))
        OR (resource_kind='cache-instance' AND action IN ('rename-cache-instance','create-cache-backup','recover-cache-instance'))
        OR (resource_kind='database-instance' AND action IN ('rename-database-instance','recover-database-instance','create-database-backup'))
        OR (resource_kind='kubernetes-cluster' AND action IN ('scale-workload','restart-workload','set-node-scheduling','drain-node','set-cronjob-suspension'))
        OR (resource_kind='dns-zone' AND action IN ('create-dns-record','set-dns-record-status','update-dns-record','delete-dns-record'))
        OR (resource_kind='load-balancer' AND action IN ('rename-load-balancer','rename-load-balancer-listener','rename-load-balancer-target-group','set-load-balancer-backend-weight','detach-load-balancer-backend','attach-load-balancer-backend'))
    ) NOT VALID;

CREATE TABLE cmp_cronjob_suspension_intents (
    operation_id text PRIMARY KEY REFERENCES cmp_instance_operations,
    uid text NOT NULL,
    namespace text NOT NULL,
    name text NOT NULL,
    generation bigint NOT NULL CHECK (generation BETWEEN 1 AND 9223372036854775806),
    suspended boolean NOT NULL,
    admission_snapshot_id uuid NOT NULL,
    admission_cluster_version text NOT NULL CHECK (length(admission_cluster_version) BETWEEN 1 AND 96),
    admission_version_observed_at timestamptz NOT NULL,
    observation_reviewer text NOT NULL DEFAULT '',
    observation_membership_revision bigint NOT NULL DEFAULT 0,
    observation_credential_revision bigint NOT NULL DEFAULT 0,
    CHECK ((observation_reviewer='' AND observation_membership_revision=0 AND observation_credential_revision=0)
        OR (observation_reviewer<>'' AND observation_membership_revision>0 AND observation_credential_revision>0))
);

CREATE FUNCTION cmp_guard_cronjob_suspension_task() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.topic='cmp.kubernetes.cronjob-suspension.v1') <> EXISTS (
        SELECT FROM cmp_instance_operations AS o WHERE (o.tenant_id,o.operation_id,o.action)=
            (NEW.tenant_id,NEW.id,'set-cronjob-suspension')) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='CronJob suspension task topic does not match its operation';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_guard_cronjob_suspension_task
    BEFORE INSERT OR UPDATE OF topic ON cmp_operation_tasks
    FOR EACH ROW EXECUTE FUNCTION cmp_guard_cronjob_suspension_task();

CREATE OR REPLACE VIEW cmp_operation_account_wait AS
SELECT o.operation_id AS task_id,c.retry_at
FROM cmp_instance_operations AS o
JOIN cmp_operation_account_cooldowns AS c USING (tenant_id,account_id)
WHERE o.status IN ('queued','applying','observing')
  AND o.action NOT IN ('scale-workload','restart-workload','set-cronjob-suspension')
UNION ALL
SELECT i.operation_id AS task_id,c.retry_at
FROM cmp_image_copy_intents AS i
JOIN cmp_operation_account_cooldowns AS c ON (c.tenant_id,c.account_id)=(i.tenant_id,i.source_account)
UNION ALL
SELECT o.operation_id,b.next_at
FROM cmp_instance_operations AS o
JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
JOIN cmp_operation_dispatch_budgets AS b ON b.provider=a.provider
    AND b.tenant_id IN ('',o.tenant_id) AND b.account_id IN ('',o.account_id)
    AND b.region IN ('*',o.region) AND b.action IN ('',o.action)
WHERE o.status='queued' AND o.action NOT IN ('scale-workload','restart-workload','set-cronjob-suspension') AND b.next_at>statement_timestamp()
UNION ALL
SELECT o.operation_id,c.retry_at
FROM cmp_instance_operations AS o
JOIN cmp_workload_operation_cooldowns AS c USING (scope_id,external_id)
WHERE o.status IN ('queued','applying','observing') AND o.action IN ('scale-workload','restart-workload','set-cronjob-suspension')
  AND c.retry_at>statement_timestamp();

CREATE OR REPLACE FUNCTION cmp_account_operation_rollout_revision(
    tenant text, account text, region text, action text
) RETURNS bigint LANGUAGE sql STABLE AS $$
    SELECT COALESCE((
        SELECT CASE
            WHEN a.provider='kubernetes-site' AND
                (a.mode<>'write_enabled' OR p.revision IS NULL OR $4 NOT IN ('scale-workload','restart-workload','set-node-scheduling','drain-node','set-cronjob-suspension')
                 OR split_part(COALESCE(a.remote_identity,''),':',3)<>$3) THEN -1
            WHEN p.revision IS NULL THEN 0
            WHEN p.rules @> jsonb_build_array(jsonb_build_object('region',$3,'action',$4)) THEN p.revision
            ELSE -1 END
        FROM cmp_cloud_accounts AS a LEFT JOIN LATERAL (
            SELECT r.revision,r.rules FROM cmp_account_operation_rollouts AS r
            WHERE (r.tenant_id,r.account_id)=(a.tenant_id,a.account_id)
            ORDER BY r.revision DESC LIMIT 1
        ) AS p ON true
        WHERE (a.tenant_id,a.account_id)=($1,$2)
    ),0)
$$;

CREATE OR REPLACE FUNCTION cmp_record_operation_first_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.first_lease_at IS NULL AND OLD.status = 'queued' AND OLD.attempts = 0
       AND NEW.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1','cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1','cmp.cache-recovery.alibaba-classic.v1','cmp.cache-recovery.huawei-cluster.v1','cmp.bucket.public-access-block.v1','cmp.database-backup.huawei.v1','cmp.database-backup.alibaba.v1','cmp.database-backup.tencent.v1','cmp.database-backup.rds.v2','cmp.database-recovery.backup.v1','cmp.database-recovery.huawei.v1','cmp.database-recovery.tencent-postgresql.v1','cmp.database-recovery.alibaba-postgresql.v1','cmp.database-recovery.alibaba-sqlserver.v1','cmp.database-recovery.tencent-sqlserver.v1','cmp.database-recovery.tencent-sqlserver-point.v1','cmp.database-recovery.tencent-sqlserver-selected.v1','cmp.database-recovery.tencent-sqlserver-file.v1','cmp.database-recovery.tencent-sqlserver-regional.v1','cmp.database-recovery.tencent-sqlserver-regional-point.v1','cmp.database-recovery.tencent-sqlserver-regional-file.v1','cmp.kubernetes.workload-restart.v1','cmp.kubernetes.node-scheduling.v1','cmp.kubernetes.node-drain.v1','cmp.kubernetes.cronjob-suspension.v1')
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
        AND t.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.instance.deletion-observation.v1','cmp.instance.volume-observation.v1','cmp.instance.alibaba-deletion-observation.v1','cmp.instance.tencent-retirement-observation.v1','cmp.instance.huawei-deletion-observation.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1','cmp.cache-backup.tencent.v1','cmp.cache-backup.alibaba.v1','cmp.cache-recovery.tencent.v1','cmp.cache-recovery.alibaba.v1','cmp.cache-recovery.huawei.v1','cmp.cache-recovery.alibaba-classic.v1','cmp.cache-recovery.huawei-cluster.v1','cmp.bucket.public-access-block.v1','cmp.database-backup.huawei.v1','cmp.database-backup.alibaba.v1','cmp.database-backup.tencent.v1','cmp.database-backup.rds.v2','cmp.database-recovery.backup.v1','cmp.database-recovery.huawei.v1','cmp.database-recovery.tencent-postgresql.v1','cmp.database-recovery.alibaba-postgresql.v1','cmp.database-recovery.alibaba-sqlserver.v1','cmp.database-recovery.tencent-sqlserver.v1','cmp.database-recovery.tencent-sqlserver-point.v1','cmp.database-recovery.tencent-sqlserver-selected.v1','cmp.database-recovery.tencent-sqlserver-file.v1','cmp.database-recovery.tencent-sqlserver-regional.v1','cmp.database-recovery.tencent-sqlserver-regional-point.v1','cmp.database-recovery.tencent-sqlserver-regional-file.v1','cmp.kubernetes.workload-restart.v1','cmp.kubernetes.node-scheduling.v1','cmp.kubernetes.node-drain.v1','cmp.kubernetes.cronjob-suspension.v1')
    LEFT JOIN LATERAL (
        SELECT max(retry_at) AS retry_at FROM cmp_operation_account_wait WHERE task_id=o.operation_id
    ) AS account_wait ON true
    WHERE o.status IN ('awaiting_approval','queued','applying','observing','needs_review')
) AS q
CROSS JOIN LATERAL (
    SELECT q.state='recoverable'
        AND GREATEST(q.available_at,q.created_at,q.lease_until)<=statement_timestamp()-interval '2 minutes' AS overdue
) AS timing;
