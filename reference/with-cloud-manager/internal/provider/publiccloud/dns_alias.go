package publiccloud

import (
	"context"
	"slices"

	"with-cloud-manager/internal/provider"
)

func (c *Client) checkDNSAliasChain(ctx context.Context, scope provider.Scope, zone provider.DNSZoneRef, alias provider.DNSAliasChange, observed provider.DNSRecord) error {
	if !alias.TargetsZone(zone) {
		return nil
	}
	records, err := c.ReadDNSRecords(ctx, scope, zone)
	if err != nil {
		return err
	}
	sameRecord := slices.ContainsFunc(records, func(record provider.DNSRecord) bool {
		return record.Status == observed.Status && observed.MatchesData(record)
	})
	if !sameRecord || alias.HasLoop(zone, c.name, records) {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}
