SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_project_alert_windows (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    window_id text NOT NULL CHECK (window_id ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    rules text[] NOT NULL CHECK (cardinality(rules) BETWEEN 1 AND 48),
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    cancelled_at timestamptz,
    PRIMARY KEY (tenant_id,project_id,window_id),
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects ON DELETE CASCADE,
    CHECK (ends_at>starts_at AND ends_at-starts_at<=interval '168 hours')
);

CREATE INDEX cmp_alert_windows_by_end ON cmp_project_alert_windows (tenant_id,project_id,ends_at)
    WHERE cancelled_at IS NULL;
CREATE INDEX cmp_alert_windows_recent ON cmp_project_alert_windows (tenant_id,project_id,created_at DESC,window_id);

CREATE TABLE cmp_deferred_alert_notifications (
    alert_id uuid PRIMARY KEY REFERENCES cmp_project_alerts ON DELETE CASCADE,
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    deferred_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    opening jsonb NOT NULL
);

CREATE INDEX cmp_deferred_alerts_scope ON cmp_deferred_alert_notifications (tenant_id,project_id,deferred_at,alert_id);

CREATE FUNCTION cmp_alert_window_active(tenant text, project text, rule text, at_time timestamptz)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (SELECT FROM cmp_project_alert_windows w
        WHERE (w.tenant_id,w.project_id)=(tenant,project) AND w.cancelled_at IS NULL
          AND w.starts_at<=at_time AND w.ends_at>at_time
          AND (w.rules=ARRAY['*'] OR rule=ANY(w.rules)));
$$;

CREATE FUNCTION cmp_enqueue_project_alert(event jsonb) RETURNS void LANGUAGE sql AS $$
    INSERT INTO cmp_operation_event_outbox (sink_id,public_id,event_type,alert_id,body,available_at)
    SELECT sink.sink_id,(event->>'id')::uuid,event->>'type',(event->>'alert_id')::uuid,convert_to(event::text,'UTF8'),
        -- 避免在一次事务中补发成对事件时，两者进入同一投递时间排序。
        statement_timestamp()+CASE WHEN event->>'type'='project.alert.resolved' THEN interval '1 microsecond' ELSE interval '0' END
    FROM (SELECT sink_id FROM cmp_operation_event_sinks
        WHERE (tenant_id,project_id)=(event->>'tenant',event->>'project') AND enabled AND include_alerts
          AND (alert_group_id IS NULL
              OR (event->>'type'='project.alert.opened' AND EXISTS (
                  SELECT FROM cmp_project_alert_groups g
                  WHERE (g.tenant_id,g.project_id,g.group_id)=(event->>'tenant',event->>'project',alert_group_id)
                    AND g.enabled AND (g.rules=ARRAY['*'] OR (event->>'rule')=ANY(g.rules))))
              OR (event->>'type'='project.alert.resolved' AND EXISTS (
                  SELECT FROM cmp_operation_event_outbox prior
                  WHERE prior.sink_id=cmp_operation_event_sinks.sink_id AND prior.alert_id=(event->>'alert_id')::uuid
                    AND prior.event_type='project.alert.opened')))
        FOR SHARE) AS sink
    ON CONFLICT (sink_id,alert_id,event_type) WHERE alert_id IS NOT NULL DO NOTHING;
$$;

CREATE OR REPLACE FUNCTION cmp_capture_alert_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    change text;
    change_time timestamptz;
    actor text;
    event jsonb;
    deferred jsonb;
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
    IF change='acknowledged' THEN
        RETURN NEW;
    END IF;
    event := jsonb_build_object('id',gen_random_uuid(),'schema_version',1,'type','project.alert.' || change,
        'occurred_at',change_time,'tenant',NEW.tenant_id,'project',NEW.project_id,'alert_id',NEW.alert_id,
        'revision',NEW.revision,'rule',NEW.rule,'subject_id',NEW.subject_id,'resource_kind',NEW.resource_kind,
        'account',NEW.account_id,'region',NEW.region,'source_status',NEW.source_status)
        || jsonb_strip_nulls(jsonb_build_object('asset_id',NEW.asset_id,'resolution_reason',NEW.resolution_reason));
    IF change='opened' AND cmp_alert_window_active(NEW.tenant_id,NEW.project_id,NEW.rule,statement_timestamp()) THEN
        INSERT INTO cmp_deferred_alert_notifications (alert_id,tenant_id,project_id,opening)
        VALUES (NEW.alert_id,NEW.tenant_id,NEW.project_id,event);
        RETURN NEW;
    END IF;
    IF change='resolved' THEN
        DELETE FROM cmp_deferred_alert_notifications WHERE alert_id=NEW.alert_id RETURNING opening INTO deferred;
        IF FOUND THEN
            IF cmp_alert_window_active(NEW.tenant_id,NEW.project_id,NEW.rule,statement_timestamp()) THEN
                RETURN NEW;
            END IF;
            PERFORM cmp_enqueue_project_alert(deferred);
        END IF;
    END IF;
    PERFORM cmp_enqueue_project_alert(event);
    RETURN NEW;
END;
$$;

CREATE FUNCTION cmp_release_deferred_alerts(tenant text, project text) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    pending record;
    released integer := 0;
BEGIN
    FOR pending IN
        SELECT d.alert_id,d.opening
        FROM cmp_deferred_alert_notifications d JOIN cmp_project_alerts a USING (alert_id,tenant_id,project_id)
        WHERE (d.tenant_id,d.project_id)=(tenant,project) AND a.resolved_at IS NULL
          AND NOT cmp_alert_window_active(d.tenant_id,d.project_id,a.rule,statement_timestamp())
        ORDER BY d.deferred_at,d.alert_id LIMIT 100 FOR NO KEY UPDATE OF a SKIP LOCKED
    LOOP
        PERFORM cmp_enqueue_project_alert(pending.opening);
        DELETE FROM cmp_deferred_alert_notifications WHERE alert_id=pending.alert_id;
        released := released+1;
    END LOOP;
    IF released=100 THEN
        UPDATE cmp_project_alert_checks SET next_at=LEAST(next_at,statement_timestamp()+interval '1 second')
        WHERE (tenant_id,project_id)=(tenant,project);
    END IF;
END;
$$;
