SELECT e.event_id
FROM cmp_instance_operation_events AS e
JOIN cmp_instance_operations AS o ON o.operation_id=e.operation_id
WHERE (o.tenant_id,o.project_id)=($2,$3)
  AND e.status IN ('succeeded','failed') AND o.status=e.status
  AND e.recorded_at >= $4 AND e.recorded_at < $5
  AND NOT EXISTS (SELECT 1 FROM cmp_operation_event_outbox AS queued WHERE (queued.sink_id,queued.sequence)=($1,e.event_id))
ORDER BY e.recorded_at,e.event_id
LIMIT $6 FOR NO KEY UPDATE OF e SKIP LOCKED
