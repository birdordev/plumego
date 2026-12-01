package operations

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func checkDNSAliasSnapshot(ctx context.Context, tx *sql.Tx, target inventory.MutationTarget, zone provider.DNSZoneRef, alias provider.DNSAliasChange, observed time.Time) error {
	if !alias.TargetsZone(zone) {
		return nil
	}
	records, err := inventory.DNSAliasSnapshot(ctx, tx, target, zone, observed)
	if err != nil {
		return err
	}
	if alias.HasLoop(zone, target.Provider, records) {
		return ErrConflict
	}
	return nil
}
