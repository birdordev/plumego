SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_project_alert_groups (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    group_id text NOT NULL,
    enabled boolean NOT NULL,
    rules text[] NOT NULL CHECK (cardinality(rules) BETWEEN 1 AND 48),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision>0),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (tenant_id,project_id,group_id),
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects ON DELETE CASCADE
);

ALTER TABLE cmp_operation_event_sinks ADD COLUMN alert_group_id text,
    ADD CONSTRAINT cmp_alert_sink_group_scope FOREIGN KEY (tenant_id,project_id,alert_group_id)
        REFERENCES cmp_project_alert_groups (tenant_id,project_id,group_id),
    ADD CONSTRAINT cmp_alert_sink_group_enabled CHECK (alert_group_id IS NULL OR include_alerts);

CREATE INDEX cmp_alert_sink_group_members ON cmp_operation_event_sinks (tenant_id,project_id,alert_group_id)
    WHERE enabled AND alert_group_id IS NOT NULL;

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
              WHERE (tenant_id,project_id)=(NEW.tenant_id,NEW.project_id) AND enabled AND include_alerts
                AND (alert_group_id IS NULL
                    OR (change='opened' AND EXISTS (
                        SELECT FROM cmp_project_alert_groups g
                        WHERE (g.tenant_id,g.project_id,g.group_id)=(NEW.tenant_id,NEW.project_id,alert_group_id)
                        AND g.enabled AND (g.rules=ARRAY['*'] OR NEW.rule=ANY(g.rules))))
                    OR (change='resolved' AND EXISTS (
                        SELECT FROM cmp_operation_event_outbox prior
                        WHERE prior.sink_id=cmp_operation_event_sinks.sink_id AND prior.alert_id=NEW.alert_id
                            AND prior.event_type='project.alert.opened')))
              FOR SHARE) AS sink;
    END IF;
    RETURN NEW;
END;
$$;
