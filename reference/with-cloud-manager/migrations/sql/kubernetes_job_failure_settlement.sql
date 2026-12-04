, consumed AS MATERIALIZED (
    SELECT d.*,a.alert_id FROM departed AS d
    JOIN cmp_project_alerts AS a ON (a.tenant_id,a.project_id,a.rule,a.subject_id)=($1,$2,'kubernetes_job_failed',d.subject_id)
), closed AS (
    UPDATE cmp_project_alerts AS a
    SET resolved_at=GREATEST(clock_timestamp(),a.opened_at,a.acknowledged_at),revision=a.revision+1,resolution_reason='monitoring_ended'
    FROM consumed AS c WHERE a.alert_id=c.alert_id AND a.resolved_at IS NULL
)
DELETE FROM cmp_kubernetes_job_failure_observations AS evidence USING consumed AS c
WHERE (evidence.scope_id,evidence.external_id,evidence.schedule_id,evidence.enabled_at,evidence.project_id,evidence.credential_revision,evidence.job_uid)=
      (c.scope_id,c.external_id,c.schedule_id,c.enabled_at,c.project_id,c.credential_revision,c.job_uid);
