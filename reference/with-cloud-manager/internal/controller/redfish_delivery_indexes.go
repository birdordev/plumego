package controller

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/dbschema"
)

const RedfishDeliveryScanProofMigration = "0359_redfish_delivery_scan_proof"
const RedfishPendingDeliveryIndexMigration = "0360_redfish_pending_delivery_index"

func migrateRedfishDeliveryScanProof(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, RedfishDeliveryScanProofMigration); err != nil {
		return err
	}
	return dbschema.ApplyOnline(ctx, db, RedfishPendingDeliveryIndexMigration, func(ctx context.Context, conn *sql.Conn) error {
		index := dbschema.OnlineIndex{
			Name:       "cmp_redfish_pending_delivery_scan",
			Table:      "cmp_inventory_event_receipts",
			Definition: " USING btree (schedule_id, redfish_credential_revision, redfish_receipt_fence) WHERE ((redfish_scan_fence IS NULL) AND (redfish_receipt_fence IS NOT NULL))",
			Conflict:   errors.New("redfish pending delivery index definition conflicts with migration"),
		}
		return index.Ensure(ctx, conn)
	})
}
