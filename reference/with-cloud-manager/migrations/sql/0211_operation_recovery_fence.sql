SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_operation_recovery_fence (
    singleton boolean PRIMARY KEY CHECK (singleton),
    generation bigint NOT NULL CHECK (generation >= 0),
    frozen boolean NOT NULL,
    cutoff_at timestamptz,
    CHECK ((generation = 0 AND NOT frozen AND cutoff_at IS NULL)
        OR (generation > 0 AND cutoff_at IS NOT NULL))
);

INSERT INTO cmp_operation_recovery_fence VALUES (true, 0, false, NULL);

CREATE TABLE cmp_operation_recovery_fence_events (
    generation bigint NOT NULL CHECK (generation > 0),
    action text NOT NULL CHECK (action IN ('freeze','thaw')),
    evidence_ref text NOT NULL CHECK (length(evidence_ref) BETWEEN 1 AND 200),
    database_user name NOT NULL DEFAULT session_user,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (generation,action),
    UNIQUE (action,evidence_ref)
);

CREATE FUNCTION cmp_operation_recovery_allows(admitted_at timestamptz, require_open boolean) RETURNS boolean
LANGUAGE plpgsql AS $$
DECLARE allowed boolean;
BEGIN
    SELECT (NOT require_open OR NOT frozen) AND admitted_at IS NOT NULL AND (cutoff_at IS NULL OR admitted_at > cutoff_at)
      INTO allowed FROM cmp_operation_recovery_fence WHERE singleton FOR SHARE;
    RETURN COALESCE(allowed,false);
END;
$$;

CREATE FUNCTION cmp_guard_operation_recovery_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF cmp_operation_recovery_allows(OLD.created_at,NEW.status='applying') THEN
        RETURN NEW;
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER cmp_operation_recovery_transition_guard
    BEFORE UPDATE OF status ON cmp_instance_operations FOR EACH ROW
    WHEN (OLD.status IS DISTINCT FROM NEW.status AND (NEW.status='applying' OR
        (OLD.status='awaiting_approval' AND NEW.status='failed' AND NEW.outcome_reason='approval_expired')))
    EXECUTE FUNCTION cmp_guard_operation_recovery_change();

CREATE FUNCTION cmp_guard_operation_launch_replay() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF cmp_operation_recovery_allows((SELECT created_at FROM cmp_instance_operations WHERE operation_id=NEW.operation_id),true) THEN
        RETURN NEW;
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER cmp_operation_recovery_replay_guard
    BEFORE UPDATE OF replayed_at ON cmp_instance_launches FOR EACH ROW
    WHEN (NEW.replayed_at IS NOT NULL AND OLD.replayed_at IS DISTINCT FROM NEW.replayed_at)
    EXECUTE FUNCTION cmp_guard_operation_launch_replay();

CREATE OR REPLACE VIEW cmp_operation_cooldown_blocked_claims AS
SELECT task_id FROM cmp_operation_account_wait WHERE retry_at>statement_timestamp()
UNION ALL
SELECT o.operation_id FROM cmp_instance_operations AS o
WHERE o.status='queued' AND (
    (SELECT frozen FROM cmp_operation_recovery_fence WHERE singleton) IS DISTINCT FROM false
    OR o.created_at <= (SELECT cutoff_at FROM cmp_operation_recovery_fence WHERE singleton)
);
