package operations

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func checkDNSRecordTopology(ctx context.Context, tx *sql.Tx, target inventory.MutationTarget, zone provider.DNSZoneRef, proposed provider.DNSRecord, observed time.Time) error {
	if !proposed.NeedsTopologyCheck(zone) {
		return nil
	}
	records, err := inventory.DNSRecordTopologySnapshot(ctx, tx, target, zone, observed)
	if err != nil {
		return err
	}
	if proposed.ConflictsWithTopology(zone, target.Provider, records) {
		return ErrConflict
	}
	return nil
}
