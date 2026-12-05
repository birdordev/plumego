WITH scoped AS (
    SELECT s.schedule_id,s.account_id,a.provider,s.region,s.kind,s.target_id,s.next_at,i.scope_id,a.credential_revision,s.scheduled_at,
        CASE WHEN s.lease_until>transaction_timestamp() THEN s.lease_until END AS schedule_lease_until,
        CASE WHEN $6 AND s.kind='kubernetes-workload-watch' THEN watch.lease_until
             WHEN d.lease_until>transaction_timestamp() THEN d.lease_until END AS account_lease_until,
        CASE WHEN NOT ($6 AND s.kind='kubernetes-workload-watch') AND d.cooldown_until>transaction_timestamp()
             THEN d.cooldown_until END AS account_cooldown_until,
        CASE WHEN s.target_id<>'' AND s.last_verified_success_revision=a.credential_revision
                  AND s.last_verified_success_at>=s.scheduled_at THEN s.last_verified_success_at
             WHEN s.target_id='' AND i.completed_credential_revision=a.credential_revision
                  AND (NOT $6 OR i.completed_at>=s.scheduled_at) THEN i.completed_at END AS completed_at,
        CASE WHEN s.target_id<>'' THEN COALESCE(s.lease_until>transaction_timestamp(),false)
             ELSE COALESCE(i.credential_revision=a.credential_revision AND i.running AND i.lease_until>transaction_timestamp(),false)
             END AS running
    FROM cmp_inventory_schedules AS s
    JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
    LEFT JOIN cmp_inventory_scopes AS i ON s.target_id='' AND
        (i.tenant_id,i.account_id,i.region,i.kind)=(s.tenant_id,s.account_id,s.region,s.kind)
    LEFT JOIN cmp_inventory_account_dispatch AS d ON (d.tenant_id,d.account_id)=(s.tenant_id,s.account_id)
    LEFT JOIN LATERAL (
        -- 饱和时，按租约额度取出能使订阅重新可领取的截止时间。
        SELECT active.lease_until FROM cmp_inventory_schedules AS active
        WHERE $6 AND s.kind='kubernetes-workload-watch'
            AND (active.tenant_id,active.account_id)=(s.tenant_id,s.account_id)
            AND active.kind='kubernetes-workload-watch' AND active.lease_until>transaction_timestamp()
        ORDER BY active.lease_until DESC LIMIT 1 OFFSET $7
    ) AS watch ON true
    WHERE a.tenant_id=$1 AND a.mode IN ('read_only','write_enabled') AND s.enabled
        AND CASE WHEN $6 THEN
            (a.provider='redfish' AND s.target_id='' AND s.kind IN ('region','bare-metal'))
            OR (a.provider='kubernetes-site' AND
                ((s.target_id='' AND s.kind='kubernetes-cluster') OR
                 (a.project_id=$2 AND s.target_id<>'' AND s.kind IN ('kubernetes-claims','kubernetes-services','kubernetes-ingresses','kubernetes-namespace-policies','kubernetes-workload-policies','kubernetes-network-policies','kubernetes-storage-classes','kubernetes-volume-snapshots','kubernetes-nodes','kubernetes-workloads','kubernetes-workload-watch'))))
        ELSE s.target_id='' AND s.kind NOT IN
            ('object-bucket-encryption','object-bucket-versioning','object-bucket-acl','object-bucket-public-access-block','object-bucket-replication','object-bucket-lifecycle','object-bucket-retention')
        END
        AND (a.project_id=$2 OR EXISTS (
            SELECT 1 FROM cmp_cloud_account_grants AS g
            WHERE (g.tenant_id,g.account_id,g.project_id)=(a.tenant_id,a.account_id,$2)
        ))
        AND ($3='' OR a.provider=$3) AND ($4='' OR a.account_id=$4)
), freshness AS (
    SELECT scoped.*,CASE
        WHEN completed_at IS NULL THEN 'pending'
        WHEN completed_at>=transaction_timestamp()-$5*interval '1 second' THEN 'fresh'
        ELSE 'stale' END AS state,
    CASE
        WHEN schedule_lease_until IS NOT NULL THEN 'leased'
        WHEN next_at>transaction_timestamp() AND (account_cooldown_until IS NULL OR next_at>=account_cooldown_until) THEN 'scheduled'
        WHEN account_cooldown_until IS NOT NULL THEN 'cooldown'
        WHEN account_lease_until IS NOT NULL THEN 'account_busy'
        ELSE 'ready' END AS dispatch_state
    FROM scoped
)
