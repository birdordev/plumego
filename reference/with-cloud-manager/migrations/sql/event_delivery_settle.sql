WITH settled AS (
    UPDATE cmp_operation_event_outbox SET
        delivered_at=CASE WHEN $4='delivered' THEN clock_timestamp() END,
        failed_at=CASE WHEN $4='failed' THEN clock_timestamp() END,
        available_at=CASE WHEN $4='retry' THEN clock_timestamp()+$5*interval '1 millisecond' ELSE available_at END,
        failure=NULLIF($6,''),http_status=NULLIF($7,0),lease_token=NULL,lease_until=NULL
    WHERE (sink_id,public_id,lease_token)=($1,$2::uuid,$3) AND lease_until>clock_timestamp()
      AND delivered_at IS NULL AND failed_at IS NULL
    RETURNING sink_id,public_id,is_terminal_backfill
), released AS (
    UPDATE cmp_event_receiver_turns AS turn SET lease_token=NULL,lease_until=NULL
    FROM settled WHERE (turn.sink_id,turn.is_terminal_backfill,turn.lease_token)=
        (settled.sink_id,settled.is_terminal_backfill,$3)
)
SELECT public_id::text FROM settled
