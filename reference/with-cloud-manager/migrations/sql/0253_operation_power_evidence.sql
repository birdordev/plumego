SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_instance_operation_events
    ADD COLUMN power_evidence_reason text,
    ADD COLUMN power_receipt_present boolean;

CREATE FUNCTION cmp_capture_operation_power_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    SELECT o.outcome_reason, NULLIF(o.provider_request_id, '') IS NOT NULL
        INTO NEW.power_evidence_reason, NEW.power_receipt_present
    FROM cmp_instance_operations AS o
    WHERE o.operation_id = NEW.operation_id
      AND o.status = NEW.status
      AND o.resource_kind = 'instance'
      AND o.action IN ('start','stop')
      AND (o.status, o.outcome_reason) IN (
          ('applying','dispatch_recorded'),
          ('observing','provider_accepted'),
          ('observing','submission_outcome_unknown'),
          ('succeeded','desired_state_observed')
      );
    RETURN NEW;
END $$;

CREATE TRIGGER cmp_operation_power_evidence
    BEFORE INSERT ON cmp_instance_operation_events
    FOR EACH ROW WHEN (NEW.status IN ('applying','observing','succeeded'))
    EXECUTE FUNCTION cmp_capture_operation_power_evidence();
