WITH deliveries AS MATERIALIZED (
    SELECT o AS operation,e AS event,COALESCE(original.public_id,gen_random_uuid()) AS public_id,
        o.resource_kind || '.operation.' || e.status AS topic,original.body
    FROM cmp_instance_operation_events AS e
    JOIN cmp_instance_operations AS o ON o.operation_id=e.operation_id
    LEFT JOIN LATERAL (
        SELECT queued.public_id,queued.body
        FROM cmp_operation_event_sinks AS sink
        JOIN cmp_operation_event_outbox AS queued ON (queued.sink_id,queued.sequence)=(sink.sink_id,e.event_id)
        WHERE (sink.tenant_id,sink.project_id)=($2,$3) AND queued.event_type=o.resource_kind || '.operation.' || e.status
        ORDER BY sink.sink_id LIMIT 1
    ) AS original ON true
    WHERE e.event_id=ANY($4::bigint[]) AND (o.tenant_id,o.project_id)=($2,$3) AND e.status=o.status
)
INSERT INTO cmp_operation_event_outbox (sink_id,sequence,public_id,event_type,body,is_terminal_backfill)
SELECT $1,(event).event_id,public_id,topic,COALESCE(body,cmp_operation_delivery_body(operation,event,public_id)),true
FROM deliveries
ON CONFLICT (sink_id,sequence) WHERE sequence IS NOT NULL DO NOTHING
