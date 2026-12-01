SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_event_sinks
    ADD COLUMN admission_schema_version smallint NOT NULL DEFAULT 1
        CHECK (admission_schema_version IN (1,2));

CREATE OR REPLACE FUNCTION cmp_record_operation_admission() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    delivery_id uuid := gen_random_uuid();
    topic constant text := 'operation.admission.accepted';
BEGIN
    INSERT INTO cmp_operation_event_outbox (sink_id,admission_sequence,public_id,event_type,body)
    SELECT sink.sink_id,NEW.event_id,delivery_id,topic,convert_to((jsonb_build_object(
        'id',delivery_id,'sequence',NEW.event_id::text,'schema_version',sink.admission_schema_version,
        'type',topic,'occurred_at',NEW.recorded_at,'accepted_at',op.created_at,
        'tenant',op.tenant_id,'project',op.project_id,'operation_id',op.operation_id,
        'admission_id','cmp-op-admission-v1:' || op.operation_id,
        'account',op.account_id,'region',op.region,'resource_kind',op.resource_kind,
        'action',op.action,'status',NEW.status) || CASE WHEN sink.admission_schema_version=2 THEN
            jsonb_build_object('asset_id',COALESCE(op.external_id,''),'volume_id',COALESCE(op.volume_id,''))
        ELSE '{}'::jsonb END)::text,'UTF8')
    FROM cmp_instance_operations AS op
    JOIN LATERAL (SELECT sink_id,admission_schema_version FROM cmp_operation_event_sinks AS s
        WHERE (s.tenant_id,s.project_id)=(op.tenant_id,op.project_id) AND s.enabled AND s.include_admissions
        FOR SHARE) AS sink ON true
    WHERE op.operation_id=NEW.operation_id
        AND NOT EXISTS (SELECT 1 FROM cmp_instance_operation_events AS prior
            WHERE prior.operation_id=NEW.operation_id AND prior.event_id<NEW.event_id);
    RETURN NEW;
END;
$$;
