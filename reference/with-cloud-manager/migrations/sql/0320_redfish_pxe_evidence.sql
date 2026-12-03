SET LOCAL lock_timeout = '2s';

CREATE OR REPLACE FUNCTION cmp_capture_operation_power_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    SELECT o.outcome_reason, NULLIF(o.provider_request_id, '') IS NOT NULL
        INTO NEW.power_evidence_reason, NEW.power_receipt_present
    FROM cmp_instance_operations AS o
    WHERE o.operation_id = NEW.operation_id
      AND o.status = NEW.status
      AND ((o.resource_kind = 'instance' AND o.action IN ('start','stop'))
        OR (o.resource_kind = 'bare-metal' AND o.action IN (
            'power-on-bare-metal','shutdown-bare-metal','stage-bare-metal-pxe','cancel-bare-metal-pxe')))
      AND (o.status, o.outcome_reason) IN (
          ('applying','dispatch_recorded'),
          ('observing','provider_accepted'),
          ('observing','submission_outcome_unknown'),
          ('observing','power_already_in_state'),
          ('observing','power_submission_not_sent'),
          ('observing','boot_override_already_in_state'),
          ('observing','boot_override_not_applied'),
          ('succeeded','desired_state_observed'),
          ('succeeded','desired_boot_override_observed')
      );
    RETURN NEW;
END $$;
