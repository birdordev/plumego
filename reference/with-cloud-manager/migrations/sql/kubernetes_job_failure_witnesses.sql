, departed AS MATERIALIZED (
    SELECT evidence.*,m.account_id,m.region,m.scope_id::text||'/'||m.cluster_id||'/'||evidence.job_uid AS subject_id
    FROM monitored AS m
    JOIN cmp_kubernetes_job_failure_observations AS evidence
        ON (evidence.scope_id,evidence.external_id,evidence.schedule_id,evidence.enabled_at,evidence.credential_revision)=
           (m.scope_id,m.cluster_id,m.schedule_id,m.scheduled_at,m.credential_revision)
    JOIN cmp_inventory_schedules AS plan ON plan.schedule_id=m.schedule_id
    JOIN cmp_cloud_accounts AS owner ON (owner.tenant_id,owner.account_id)=($1,m.account_id)
    WHERE evidence.project_id=$2 AND m.current_cluster AND evidence.expires_at>transaction_timestamp()
        AND evidence.finished_at>=transaction_timestamp()-make_interval(secs=>GREATEST(3*plan.interval_seconds,$3))
        AND plan.enabled AND plan.scheduled_at=evidence.enabled_at
        AND owner.project_id=$2 AND owner.credential_revision=evidence.credential_revision
        AND owner.mode IN ('read_only','write_enabled')
    FOR SHARE OF plan,owner FOR UPDATE OF evidence
)
