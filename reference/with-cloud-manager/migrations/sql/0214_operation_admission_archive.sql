SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_event_outbox
    ADD COLUMN admission_sequence bigint,
    ADD CONSTRAINT cmp_event_outbox_admission_event FOREIGN KEY (admission_sequence)
        REFERENCES cmp_instance_operation_events(event_id) NOT VALID,
    DROP CONSTRAINT cmp_event_outbox_source,
    ADD CONSTRAINT cmp_event_outbox_source CHECK (
        (sequence IS NOT NULL AND alert_id IS NULL AND admission_sequence IS NULL
            AND (event_type='change.ticket.requested' OR event_type ~
                '^(instance|network|subnet|security-group|security-group-rule|elastic-ip|snapshot|volume|image|load-balancer|dns-zone|kubernetes-cluster|database-instance|cache-instance|bare-metal|object-bucket)\.operation\.(succeeded|failed|needs_review)$')) OR
        (sequence IS NULL AND alert_id IS NOT NULL AND admission_sequence IS NULL
            AND event_type IN ('project.alert.opened','project.alert.resolved')) OR
        (sequence IS NULL AND alert_id IS NULL AND admission_sequence IS NOT NULL
            AND event_type='operation.admission.accepted')) NOT VALID;

CREATE UNIQUE INDEX cmp_event_outbox_admission ON cmp_operation_event_outbox (admission_sequence,sink_id)
    WHERE admission_sequence IS NOT NULL;

CREATE FUNCTION cmp_record_operation_admission() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    delivery_id uuid := gen_random_uuid();
    topic constant text := 'operation.admission.accepted';
BEGIN
    INSERT INTO cmp_operation_event_outbox (sink_id,admission_sequence,public_id,event_type,body)
    SELECT sink.sink_id,NEW.event_id,delivery_id,topic,convert_to(jsonb_build_object(
        'id',delivery_id,'sequence',NEW.event_id::text,'schema_version',1,
        'type',topic,'occurred_at',NEW.recorded_at,'accepted_at',op.created_at,
        'tenant',op.tenant_id,'project',op.project_id,'operation_id',op.operation_id,
        'admission_id','cmp-op-admission-v1:' || op.operation_id,
        'account',op.account_id,'region',op.region,'resource_kind',op.resource_kind,
        'action',op.action,'status',NEW.status)::text,'UTF8')
    FROM cmp_instance_operations AS op
    JOIN LATERAL (SELECT sink_id FROM cmp_operation_event_sinks AS s
        WHERE (s.tenant_id,s.project_id)=(op.tenant_id,op.project_id) AND s.enabled AND s.include_admissions
        FOR SHARE) AS sink ON true
    WHERE op.operation_id=NEW.operation_id
        AND NOT EXISTS (SELECT 1 FROM cmp_instance_operation_events AS prior
            WHERE prior.operation_id=NEW.operation_id AND prior.event_id<NEW.event_id);
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_operation_admission_delivery AFTER INSERT ON cmp_instance_operation_events FOR EACH ROW
    WHEN (NEW.status IN ('queued','awaiting_approval')) EXECUTE FUNCTION cmp_record_operation_admission();
