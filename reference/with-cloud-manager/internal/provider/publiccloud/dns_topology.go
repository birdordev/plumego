package publiccloud

import (
	"context"
	"slices"

	"with-cloud-manager/internal/provider"
)

func (c *Client) checkDNSRecordTopology(ctx context.Context, scope provider.Scope, zone provider.DNSZoneRef, proposed provider.DNSRecord, observed provider.DNSRecord) error {
	if !proposed.NeedsTopologyCheck(zone) {
		return nil
	}
	records, err := c.ReadDNSRecords(ctx, scope, zone)
	if err != nil {
		return err
	}
	sameRecord := slices.ContainsFunc(records, func(record provider.DNSRecord) bool {
		return record.Status == observed.Status && observed.MatchesData(record)
	})
	if !sameRecord || proposed.ConflictsWithTopology(zone, c.name, records) {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}
