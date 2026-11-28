SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_project_alerts DROP CONSTRAINT cmp_project_alerts_rule_check,
    ADD CONSTRAINT cmp_project_alerts_rule_check CHECK (rule IN (
        'operation_review','operation_delayed','scan_failures','scan_stale','billing_budget_warning','billing_budget_exceeded',
        'bucket_encryption_unconfigured','bucket_versioning_inactive','tag_noncompliant',
        'operation_queue_recovery','operation_queue_anomaly','database_backup_coverage','database_restore_coverage',
        'instance_power_drift')) NOT VALID;

ALTER TABLE cmp_project_alerts
    ADD COLUMN asset_id text,
    ADD COLUMN resolution_reason text,
    ADD CONSTRAINT cmp_project_alert_power_asset CHECK (
        (rule='instance_power_drift')=(asset_id IS NOT NULL)
        AND (asset_id IS NULL OR (asset_id<>'' AND resource_kind='instance'))
    ) NOT VALID,
    ADD CONSTRAINT cmp_project_alert_resolution_reason CHECK (
        (rule='instance_power_drift' AND resolved_at IS NOT NULL)=(resolution_reason IS NOT NULL)
        AND (resolution_reason IS NULL OR resolution_reason IN ('aligned','monitoring_ended'))
    ) NOT VALID;

CREATE OR REPLACE FUNCTION cmp_capture_alert_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    change text;
    change_time timestamptz;
    actor text;
    delivery_id uuid;
    topic text;
BEGIN
    IF TG_OP='INSERT' THEN
        change := 'opened';
        change_time := NEW.opened_at;
    ELSIF OLD.resolved_at IS NULL AND NEW.resolved_at IS NOT NULL THEN
        change := 'resolved';
        change_time := NEW.resolved_at;
    ELSIF OLD.acknowledged_at IS NULL AND NEW.acknowledged_at IS NOT NULL THEN
        change := 'acknowledged';
        change_time := NEW.acknowledged_at;
        actor := NEW.acknowledged_by;
    ELSE
        RETURN NEW;
    END IF;
    INSERT INTO cmp_project_audit (tenant_id,project_id,category,action,subject_id,resource_kind,
                                   account_id,region,actor_id,outcome,revision,occurred_at)
    VALUES (NEW.tenant_id,NEW.project_id,'alert',change,NEW.alert_id::text,NEW.resource_kind,
            NEW.account_id,NEW.region,actor,NEW.rule,NEW.revision,change_time);
    IF change IN ('opened','resolved') THEN
        delivery_id := gen_random_uuid();
        topic := 'project.alert.' || change;
        INSERT INTO cmp_operation_event_outbox (sink_id,public_id,event_type,alert_id,body)
        SELECT sink.sink_id,delivery_id,topic,NEW.alert_id,convert_to((jsonb_build_object(
            'id',delivery_id,'schema_version',1,'type',topic,'occurred_at',change_time,
            'tenant',NEW.tenant_id,'project',NEW.project_id,'alert_id',NEW.alert_id,'revision',NEW.revision,
            'rule',NEW.rule,'subject_id',NEW.subject_id,'resource_kind',NEW.resource_kind,
            'account',NEW.account_id,'region',NEW.region,'source_status',NEW.source_status)
            || jsonb_strip_nulls(jsonb_build_object('asset_id',NEW.asset_id,'resolution_reason',NEW.resolution_reason)))::text,'UTF8')
        FROM (SELECT sink_id FROM cmp_operation_event_sinks
              WHERE (tenant_id,project_id)=(NEW.tenant_id,NEW.project_id) AND enabled AND include_alerts FOR SHARE) AS sink;
    END IF;
    RETURN NEW;
END;
$$;
