SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_inventory_event_receipts
    ADD COLUMN redfish_receipt_fence bigint,
    ADD COLUMN redfish_credential_revision bigint,
    ADD COLUMN redfish_source_revision bigint,
    ADD CONSTRAINT cmp_redfish_delivery_receipt_binding CHECK (
        (redfish_receipt_fence IS NULL AND redfish_credential_revision IS NULL AND redfish_source_revision IS NULL)
        OR (event_id LIKE 'native:redfish:%' AND kind='bare-metal'
            AND redfish_receipt_fence IS NOT NULL AND redfish_receipt_fence>=0
            AND redfish_credential_revision IS NOT NULL AND redfish_credential_revision>0
            AND redfish_source_revision IS NOT NULL AND redfish_source_revision>0)
    );
