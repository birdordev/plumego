, observed AS MATERIALIZED (
    SELECT m.scope_id::text||'/'||m.cluster_id||'/'||workload.uid AS subject_id,m.cluster_id,m.account_id,m.region,
        CASE workload.kind WHEN 'Deployment' THEN 'kubernetes_deployment_rollout_deadline' ELSE 'kubernetes_job_failed' END AS rule,
        CASE
            WHEN workload.kind='Deployment' AND workload.rollout_state='deadline_exceeded' THEN 'deadline_exceeded'
            WHEN workload.kind='Job' AND job.state='failed' AND job.finished_at BETWEEN m.failure_from AND m.last_finished_at
                AND job.failure_code IN ('backoff_limit_exceeded','deadline_exceeded','pod_failure_policy','failed')
                THEN job.failure_code
        END AS failure,
        CASE WHEN workload.kind='Deployment' THEN workload.rollout_state END AS rollout_state
    FROM monitored AS m CROSS JOIN LATERAL jsonb_to_recordset(m.workloads) AS workload(uid text,kind text,rollout_state text,job jsonb)
    LEFT JOIN LATERAL jsonb_to_record(workload.job) AS job(state text,finished_at timestamptz,failure_code text) ON workload.kind='Job'
    WHERE workload.kind IN ('Deployment','Job')
), closing AS (
    SELECT a.alert_id,CASE WHEN w.rollout_state='complete' THEN 'aligned' ELSE 'monitoring_ended' END AS reason
    FROM cmp_project_alerts AS a
    LEFT JOIN monitored AS m ON (m.account_id,m.region,m.cluster_id)=(a.account_id,a.region,a.asset_id)
    LEFT JOIN observed AS w ON (w.rule,w.subject_id)=(a.rule,a.subject_id)
    WHERE (a.tenant_id,a.project_id)=($1,$2) AND a.rule IN ('kubernetes_deployment_rollout_deadline','kubernetes_job_failed')
        AND a.resolved_at IS NULL AND (m.scope_id IS NULL OR (m.workloads IS NOT NULL AND (
            w.subject_id IS NULL OR w.rollout_state IN ('complete','scaled_to_zero')
        )))
), resolved AS (
    UPDATE cmp_project_alerts AS a
    SET resolved_at=GREATEST(clock_timestamp(),a.opened_at,a.acknowledged_at),revision=a.revision+1,resolution_reason=c.reason
    FROM closing AS c WHERE a.alert_id=c.alert_id AND a.resolved_at IS NULL
), inserted AS (
    INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,asset_id,resource_kind,account_id,region,source_status)
    SELECT $1,$2,w.rule,w.subject_id,w.cluster_id,'kubernetes-cluster',w.account_id,w.region,w.failure
    FROM observed AS w WHERE w.failure IS NOT NULL
    UNION ALL
    SELECT $1,$2,'kubernetes_job_failed',d.subject_id,d.external_id,'kubernetes-cluster',d.account_id,d.region,d.failure_code
    FROM departed AS d
    WHERE NOT EXISTS (SELECT 1 FROM observed AS w WHERE w.rule='kubernetes_job_failed' AND w.subject_id=d.subject_id)
    ON CONFLICT DO NOTHING
)
SELECT EXISTS(SELECT 1 FROM departed);
