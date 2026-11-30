package delivery

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/dbschema"
)

const DeliveryLaneIndexMigration = "0235_event_delivery_lane_index"

var ErrDeliveryLaneIndexConflict = errors.New("event delivery lane index definition conflicts with migration")

// MigrateDeliveryLaneIndex 为两类待投递事件建立可在线重试的领取索引。
func MigrateDeliveryLaneIndex(ctx context.Context, db *sql.DB) error {
	return dbschema.ApplyOnline(ctx, db, DeliveryLaneIndexMigration, func(ctx context.Context, conn *sql.Conn) error {
		index := dbschema.OnlineIndex{Name: "cmp_event_outbox_lane_due", Table: "cmp_operation_event_outbox",
			Conflict:   ErrDeliveryLaneIndexConflict,
			Definition: " USING btree (sink_id, is_terminal_backfill, available_at, sequence, public_id) WHERE ((delivered_at IS NULL) AND (failed_at IS NULL))"}
		return index.Ensure(ctx, conn)
	})
}
