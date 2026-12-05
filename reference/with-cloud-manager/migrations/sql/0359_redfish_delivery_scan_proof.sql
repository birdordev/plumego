SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_event_receipts
    ADD COLUMN redfish_scan_fence bigint,
    ADD COLUMN redfish_scan_generation bigint,
    ADD COLUMN redfish_scan_started_at timestamptz,
    ADD COLUMN redfish_scan_completed_at timestamptz,
    ADD CONSTRAINT cmp_redfish_delivery_scan_proof CHECK (
        (redfish_scan_fence IS NULL AND redfish_scan_generation IS NULL
            AND redfish_scan_started_at IS NULL AND redfish_scan_completed_at IS NULL)
        OR (redfish_receipt_fence IS NOT NULL AND redfish_scan_fence IS NOT NULL
            AND redfish_scan_fence > redfish_receipt_fence
            AND redfish_scan_generation IS NOT NULL AND redfish_scan_generation > 0
            AND redfish_scan_started_at IS NOT NULL AND redfish_scan_started_at >= accepted_at
            AND redfish_scan_completed_at IS NOT NULL AND redfish_scan_completed_at >= redfish_scan_started_at)
    ) NOT VALID;

CREATE FUNCTION cmp_pin_redfish_delivery_scan(evidence cmp_redfish_scheduled_scan_evidence)
RETURNS void LANGUAGE sql AS $$
    UPDATE cmp_inventory_event_receipts AS receipt
    SET redfish_scan_fence = evidence.schedule_fence,
        redfish_scan_generation = evidence.generation,
        redfish_scan_started_at = evidence.started_at,
        redfish_scan_completed_at = evidence.completed_at
    FROM cmp_inventory_scopes AS scope
    WHERE scope.scope_id = evidence.scope_id
        AND (receipt.tenant_id,receipt.account_id,receipt.region,receipt.kind) =
            (scope.tenant_id,scope.account_id,scope.region,scope.kind)
        AND receipt.schedule_id = evidence.schedule_id
        AND receipt.redfish_credential_revision = evidence.credential_revision
        AND receipt.redfish_scan_fence IS NULL
        AND receipt.redfish_receipt_fence IS NOT NULL
        AND receipt.redfish_receipt_fence < evidence.schedule_fence
        AND receipt.accepted_at <= evidence.started_at;
$$;

CREATE FUNCTION cmp_record_redfish_delivery_scan_proof() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- 旧版可能已经提交尚未关联到事件回执的证明，先保留该次读数。
    IF TG_OP = 'UPDATE' THEN
        PERFORM cmp_pin_redfish_delivery_scan(OLD);
    END IF;
    PERFORM cmp_pin_redfish_delivery_scan(NEW);
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_redfish_delivery_scan_proof
AFTER INSERT OR UPDATE ON cmp_redfish_scheduled_scan_evidence
FOR EACH ROW EXECUTE FUNCTION cmp_record_redfish_delivery_scan_proof();
