SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_event_receiver_turns (
    sink_id text NOT NULL REFERENCES cmp_operation_event_sinks ON DELETE CASCADE,
    is_terminal_backfill boolean NOT NULL,
    last_claimed_at timestamptz,
    lease_token text,
    lease_until timestamptz,
    PRIMARY KEY (sink_id,is_terminal_backfill),
    CHECK ((lease_token IS NULL)=(lease_until IS NULL))
);

CREATE FUNCTION cmp_initialize_event_receiver_turns() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO cmp_event_receiver_turns (sink_id,is_terminal_backfill)
    VALUES (NEW.sink_id,false),(NEW.sink_id,true);
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_event_receiver_turns_insert AFTER INSERT ON cmp_operation_event_sinks
    FOR EACH ROW EXECUTE FUNCTION cmp_initialize_event_receiver_turns();

INSERT INTO cmp_event_receiver_turns (sink_id,is_terminal_backfill)
SELECT sink_id,lane FROM cmp_operation_event_sinks CROSS JOIN (VALUES (false),(true)) AS lanes(lane);
