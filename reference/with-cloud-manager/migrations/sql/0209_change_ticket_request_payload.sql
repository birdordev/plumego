SET LOCAL lock_timeout = '2s';

CREATE FUNCTION cmp_change_ticket_request_body(op cmp_instance_operations, event cmp_instance_operation_events, delivery_id uuid)
RETURNS bytea LANGUAGE sql STABLE AS $$
    SELECT convert_to(jsonb_strip_nulls(jsonb_build_object(
        'id',delivery_id,'sequence',(event).event_id::text,'schema_version',1,'type','change.ticket.requested',
        'occurred_at',(event).recorded_at,'tenant',(op).tenant_id,'project',(op).project_id,'operation_id',(op).operation_id,
        'policy_revision',(op).ticket_policy_revision::text,'action',(op).action,'resource_kind',(op).resource_kind,
        'account',(op).account_id,'region',(op).region,'asset_id',(op).external_id))::text,'UTF8');
$$;

CREATE OR REPLACE FUNCTION cmp_record_ticket_request() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    delivery_id uuid := gen_random_uuid();
BEGIN
    INSERT INTO cmp_operation_event_outbox (sink_id,sequence,public_id,event_type,body)
    SELECT sink.sink_id,NEW.event_id,delivery_id,'change.ticket.requested',cmp_change_ticket_request_body(op,NEW,delivery_id)
    FROM cmp_instance_operations AS op
    JOIN LATERAL (SELECT sink_id FROM cmp_operation_event_sinks AS s
        WHERE (s.tenant_id,s.project_id)=(op.tenant_id,op.project_id) AND s.enabled AND s.include_change_tickets FOR SHARE) AS sink ON true
    WHERE op.operation_id=NEW.operation_id AND op.ticket_policy_revision IS NOT NULL
        AND NOT EXISTS (SELECT 1 FROM cmp_instance_operation_events AS prior
            WHERE prior.operation_id=NEW.operation_id AND prior.status='awaiting_approval' AND prior.event_id<NEW.event_id);
    RETURN NEW;
END;
$$;
