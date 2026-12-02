SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_operations
    DROP CONSTRAINT cmp_operation_kind_action,
    ADD CONSTRAINT cmp_operation_kind_action CHECK (
        (resource_kind='bare-metal' AND action IN ('power-on-bare-metal','shutdown-bare-metal','stage-bare-metal-pxe','cancel-bare-metal-pxe'))
        OR (resource_kind='instance' AND action IN ('start','stop','reboot','delete','create','attach-volume','detach-volume','retire-instance','resize-instance'))
        OR (resource_kind='object-bucket' AND action IN ('set-bucket-versioning','enable-bucket-encryption'))
        OR (resource_kind='network' AND action IN ('create-network','delete-network'))
        OR (resource_kind='subnet' AND action IN ('create-subnet','delete-subnet'))
        OR (resource_kind='security-group' AND action IN ('create-security-group','delete-security-group'))
        OR (resource_kind='security-group-rule' AND action IN ('create-security-group-rule','revoke-security-group-rule'))
        OR (resource_kind='elastic-ip' AND action IN ('create-elastic-ip','release-elastic-ip','bind-elastic-ip','unbind-elastic-ip'))
        OR (resource_kind='snapshot' AND action IN ('create-snapshot','delete-snapshot','rollback-snapshot'))
        OR (resource_kind='image' AND action IN ('create-image','copy-image','delete-image'))
        OR (resource_kind='volume' AND action IN ('restore-snapshot','resize-volume','create-volume','release-volume'))
        OR (resource_kind='cache-instance' AND action IN ('rename-cache-instance','create-cache-backup'))
        OR (resource_kind='database-instance' AND action IN ('rename-database-instance','recover-database-instance'))
        OR (resource_kind='kubernetes-cluster' AND action='scale-workload')
        OR (resource_kind='dns-zone' AND action IN ('create-dns-record','set-dns-record-status','update-dns-record','delete-dns-record'))
        OR (resource_kind='load-balancer' AND action IN ('rename-load-balancer','rename-load-balancer-listener','rename-load-balancer-target-group','set-load-balancer-backend-weight','detach-load-balancer-backend','attach-load-balancer-backend'))
    ) NOT VALID;

CREATE TABLE cmp_cache_backup_intents (
    operation_id text PRIMARY KEY REFERENCES cmp_instance_operations,
    marker text NOT NULL UNIQUE CHECK (marker ~ '^cmp-backup-[A-Z2-7]{26}$'),
    backup_id text CHECK (backup_id ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'),
    observation_reviewer text NOT NULL DEFAULT '',
    observation_membership_revision bigint NOT NULL DEFAULT 0,
    observation_credential_revision bigint NOT NULL DEFAULT 0,
    CHECK ((observation_reviewer='' AND observation_membership_revision=0 AND observation_credential_revision=0)
        OR (observation_reviewer<>'' AND observation_membership_revision>0 AND observation_credential_revision>0))
);

DROP TRIGGER cmp_cache_rename_reservation ON cmp_instance_operations;
CREATE TRIGGER cmp_cache_rename_reservation
    AFTER INSERT OR UPDATE OF status ON cmp_instance_operations
    FOR EACH ROW WHEN (NEW.action IN ('rename-cache-instance','create-cache-backup'))
    EXECUTE FUNCTION cmp_update_cache_rename_reservation();

CREATE OR REPLACE FUNCTION cmp_record_operation_first_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.first_lease_at IS NULL AND OLD.status = 'queued' AND OLD.attempts = 0
       AND NEW.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1')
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
        AND t.topic IN ('cmp.instance.v1','cmp.instance.power-correction.v1','cmp.instance.deletion-observation.v1','cmp.instance.volume-observation.v1','cmp.instance.alibaba-deletion-observation.v1','cmp.instance.tencent-retirement-observation.v1','cmp.instance.huawei-deletion-observation.v1','cmp.load-balancer.alibaba-classic-listener-rename.v1','cmp.load-balancer.alibaba-classic-target-group-rename.v1','cmp.load-balancer.alibaba-classic-backend-weight.v1','cmp.load-balancer.alibaba-classic-backend-detach.v1','cmp.load-balancer.alibaba-classic-backend-attach.v1','cmp.dns.cname.v1','cmp.dns.mx.v1','cmp.dns.txt.v1','cmp.cache-backup.v1')
    LEFT JOIN LATERAL (
        SELECT max(retry_at) AS retry_at FROM cmp_operation_account_wait WHERE task_id=o.operation_id
    ) AS account_wait ON true
    WHERE o.status IN ('awaiting_approval','queued','applying','observing','needs_review')
) AS q
CROSS JOIN LATERAL (
    SELECT q.state='recoverable'
        AND GREATEST(q.available_at,q.created_at,q.lease_until)<=statement_timestamp()-interval '2 minutes' AS overdue
) AS timing;
