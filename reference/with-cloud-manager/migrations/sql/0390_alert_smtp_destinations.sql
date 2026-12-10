SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_event_sinks ADD COLUMN alert_mail_only boolean NOT NULL DEFAULT false;
ALTER TABLE cmp_operation_event_sinks ADD CONSTRAINT cmp_event_mail_options CHECK (
    NOT alert_mail_only OR (include_alerts AND NOT include_change_tickets AND NOT include_admissions)
) NOT VALID;

CREATE OR REPLACE FUNCTION cmp_record_operation_delivery() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    delivery_id uuid := gen_random_uuid();
BEGIN
    INSERT INTO cmp_operation_event_outbox (sink_id,sequence,public_id,event_type,body)
    SELECT sink.sink_id,NEW.event_id,delivery_id,op.resource_kind || '.operation.' || NEW.status,
        cmp_operation_delivery_body(op,NEW,delivery_id)
    FROM cmp_instance_operations AS op
    JOIN LATERAL (SELECT sink_id FROM cmp_operation_event_sinks AS s
        WHERE (s.tenant_id,s.project_id)=(op.tenant_id,op.project_id) AND s.enabled AND NOT s.alert_mail_only
        FOR SHARE) AS sink ON true
    WHERE op.operation_id=NEW.operation_id;
    RETURN NEW;
END;
$$;
