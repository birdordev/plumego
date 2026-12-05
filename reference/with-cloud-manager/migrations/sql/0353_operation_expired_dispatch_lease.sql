SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_operation_tasks ADD COLUMN expired_dispatch_lease_until timestamptz;
ALTER TABLE cmp_instance_operation_events ADD COLUMN expired_dispatch_lease_until timestamptz;

CREATE FUNCTION cmp_capture_expired_dispatch_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.lease_until < clock_timestamp() AND NEW.lease_until > clock_timestamp()
        AND EXISTS (
            SELECT 1 FROM cmp_instance_operations AS o
            WHERE (o.operation_id, o.tenant_id) = (NEW.id, NEW.tenant_id)
                AND o.resource_kind = 'instance' AND o.action IN ('start','stop')
                AND (o.status, o.outcome_reason) = ('applying','dispatch_recorded')
        )
    THEN
        NEW.expired_dispatch_lease_until := OLD.lease_until;
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER cmp_operation_expired_dispatch_lease
    BEFORE UPDATE OF lease_owner ON cmp_operation_tasks
    FOR EACH ROW WHEN (
        OLD.status = 'leased' AND NEW.status = 'leased'
        AND OLD.lease_owner IS DISTINCT FROM NEW.lease_owner
        AND NEW.attempts > OLD.attempts AND OLD.expired_dispatch_lease_until IS NULL
    )
    EXECUTE FUNCTION cmp_capture_expired_dispatch_lease();

CREATE FUNCTION cmp_observe_expired_dispatch_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    SELECT q.expired_dispatch_lease_until INTO NEW.expired_dispatch_lease_until
    FROM cmp_operation_tasks AS q JOIN cmp_instance_operations AS o
        ON (o.operation_id, o.tenant_id) = (q.id, q.tenant_id)
    WHERE o.operation_id = NEW.operation_id
        AND o.status = 'observing' AND o.outcome_reason = 'submission_outcome_unknown'
        AND q.expired_dispatch_lease_until IS NOT NULL
        AND q.expired_dispatch_lease_until < NEW.recorded_at;
    RETURN NEW;
END $$;

CREATE TRIGGER cmp_operation_observe_expired_dispatch_lease
    BEFORE INSERT ON cmp_instance_operation_events
    FOR EACH ROW WHEN (NEW.status = 'observing')
    EXECUTE FUNCTION cmp_observe_expired_dispatch_lease();
