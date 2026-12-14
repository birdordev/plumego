WITH receiver AS MATERIALIZED (
    SELECT turn.sink_id,turn.is_terminal_backfill,s.tenant_id,s.project_id,s.endpoint_hash
    FROM cmp_event_receiver_turns AS turn JOIN cmp_operation_event_sinks AS s USING (sink_id)
    CROSS JOIN LATERAL (
        SELECT 1 FROM cmp_operation_event_outbox AS pending
        WHERE (pending.sink_id,pending.is_terminal_backfill)=(turn.sink_id,turn.is_terminal_backfill)
          AND pending.delivered_at IS NULL AND pending.failed_at IS NULL
          AND pending.available_at<=statement_timestamp()
          AND (pending.lease_until IS NULL OR pending.lease_until<=statement_timestamp())
          AND NOT EXISTS (SELECT FROM cmp_project_alerts a WHERE a.alert_id=pending.alert_id
              AND a.notification_silenced_until>statement_timestamp())
        ORDER BY pending.available_at,pending.sequence NULLS LAST,pending.public_id
        LIMIT 1
    ) AS ready
    WHERE s.enabled AND turn.sink_id=ANY($1::text[]) AND turn.is_terminal_backfill=$4
      AND (turn.lease_until IS NULL OR turn.lease_until<=statement_timestamp())
    ORDER BY turn.last_claimed_at NULLS FIRST,turn.sink_id
    LIMIT 1 FOR NO KEY UPDATE OF turn SKIP LOCKED FOR SHARE OF s SKIP LOCKED
), due AS MATERIALIZED (
    SELECT r.sink_id,eligible.public_id,r.is_terminal_backfill,r.tenant_id,r.project_id,r.endpoint_hash
    FROM receiver AS r CROSS JOIN LATERAL (
        SELECT o.public_id FROM cmp_operation_event_outbox AS o
        WHERE (o.sink_id,o.is_terminal_backfill)=(r.sink_id,r.is_terminal_backfill)
          AND o.delivered_at IS NULL AND o.failed_at IS NULL AND o.available_at<=statement_timestamp()
          AND (o.lease_until IS NULL OR o.lease_until<=statement_timestamp())
          AND NOT EXISTS (SELECT FROM cmp_project_alerts a WHERE a.alert_id=o.alert_id
              AND a.notification_silenced_until>statement_timestamp())
        ORDER BY o.available_at,o.sequence NULLS LAST,o.public_id
        LIMIT 1 FOR UPDATE OF o SKIP LOCKED
    ) AS eligible
), claimed AS (
    UPDATE cmp_operation_event_outbox AS o SET
        attempts=LEAST(o.attempts+1,$2),
        lease_token=CASE WHEN o.attempts<$2 THEN $3::text END,
        lease_until=CASE WHEN o.attempts<$2 THEN clock_timestamp()+interval '30 seconds' END,
        failed_at=CASE WHEN o.attempts>=$2 THEN clock_timestamp() END,
        failure=CASE WHEN o.attempts>=$2 THEN 'lease_exhausted' ELSE o.failure END
    FROM due WHERE (o.sink_id,o.public_id)=(due.sink_id,due.public_id)
    RETURNING o.public_id,o.sink_id,o.body,o.event_type,o.attempts,due.tenant_id,due.project_id,due.endpoint_hash,
        o.failed_at IS NOT NULL AS exhausted,o.lease_token,o.lease_until,due.is_terminal_backfill
), advanced AS (
    UPDATE cmp_event_receiver_turns AS turn SET
        last_claimed_at=clock_timestamp(),lease_token=claimed.lease_token,lease_until=claimed.lease_until
    FROM claimed WHERE (turn.sink_id,turn.is_terminal_backfill)=(claimed.sink_id,claimed.is_terminal_backfill)
    RETURNING turn.sink_id,turn.is_terminal_backfill
)
SELECT claimed.public_id::text,claimed.sink_id,claimed.body,claimed.event_type,claimed.attempts,
    claimed.tenant_id,claimed.project_id,claimed.endpoint_hash,claimed.exhausted
FROM claimed JOIN advanced USING (sink_id,is_terminal_backfill)
