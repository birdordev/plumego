SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_event_receipts
    ADD COLUMN redfish_delivery_sha256 text,
    ADD CONSTRAINT cmp_redfish_delivery_digest CHECK (
        redfish_delivery_sha256 IS NULL OR (
            redfish_receipt_fence IS NOT NULL AND redfish_delivery_sha256 ~ '^[0-9a-f]{64}$'
        )
    );
