package publiccloud

import (
	"context"
	"encoding/json"
	"strconv"

	"with-cloud-manager/internal/provider"
)

type tencentCacheClone struct {
	tencentCacheRow
	UniqSubnetId, WanAddress string
	ZoneId                   int
	BillingMode              *int
	NoAuth                   *bool
	InstanceTags             []tencentCacheTag
}

func (c *Client) observeTencentCacheRecovery(ctx context.Context, scope provider.Scope, spec provider.CacheRecovery, token string, receipt provider.LaunchReceipt) (provider.Object, error) {
	if err := c.checkTencentCacheRecoveryScope(scope, spec, token); err != nil {
		return provider.Object{}, err
	}
	row, err := c.findTencentCacheClone(ctx, scope, spec, cacheRecoveryMarker(scope, token), receipt.ResourceID)
	if err != nil || row.InstanceId == "" {
		return provider.Object{}, err
	}
	engine, version := row.engineVersion()
	if row.Status == nil || row.InstanceId == spec.SourceID || row.InstanceName != spec.Name {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if *row.Status == 0 || *row.Status == 1 {
		return provider.Object{}, nil
	}
	if *row.Status != 2 || engine != "redis" || row.UniqVpcId != spec.VPC || row.UniqSubnetId != spec.Subnet || row.WanAddress != "" ||
		row.NoAuth == nil || *row.NoAuth || row.BillingMode == nil || *row.BillingMode != 0 {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	zone, err := c.tencentCacheRecoveryZone(ctx, scope.Region, spec)
	if err != nil {
		return provider.Object{}, err
	}
	if row.ZoneId != zone {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	ready, err := c.verifyTencentCacheCloneAccess(ctx, scope.Region, row.InstanceId, spec.SecurityGroup)
	if err != nil || !ready {
		return provider.Object{}, err
	}
	return cacheObject(row.InstanceId, row.InstanceName, strconv.Itoa(*row.Status), provider.TencentRedis, engine, version, row.UniqVpcId, row.Size)
}

func (c *Client) findTencentCacheClone(ctx context.Context, scope provider.Scope, spec provider.CacheRecovery, marker, receiptID string) (tencentCacheClone, error) {
	var match tencentCacheClone
	total := -1
	seen := make(map[string]struct{})
	for offset := 0; ; offset += regionalInstancePageSize {
		body, err := json.Marshal(struct {
			Offset, Limit         int
			OrderBy, InstanceName string
		}{offset, regionalInstancePageSize, "createtime", spec.Name})
		if err != nil {
			return tencentCacheClone{}, err
		}
		var page struct {
			TotalCount  *int
			InstanceSet []tencentCacheClone
		}
		if err := c.tencent(ctx, "redis", scope.Region, "DescribeInstances", "2018-04-12", body, &page); err != nil {
			return tencentCacheClone{}, err
		}
		if page.InstanceSet == nil || page.TotalCount == nil || *page.TotalCount < offset || *page.TotalCount > provider.MaxCacheBackups ||
			(total != -1 && total != *page.TotalCount) || len(page.InstanceSet) != min(regionalInstancePageSize, *page.TotalCount-offset) {
			return tencentCacheClone{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		total = *page.TotalCount
		for _, row := range page.InstanceSet {
			if _, duplicate := seen[row.InstanceId]; duplicate || row.RegionId != tencentCacheRegionID(scope.Region) ||
				!provider.ValidCacheBackupSource(provider.TencentCVM, row.InstanceId) {
				return tencentCacheClone{}, &provider.Failure{Kind: provider.InvalidResponse}
			}
			seen[row.InstanceId] = struct{}{}
			var matches, tags int
			for _, pair := range row.InstanceTags {
				if pair.TagKey == tencentCacheRecoveryTag {
					tags++
					if pair.TagValue == marker {
						matches++
					}
				}
			}
			if matches == 0 && row.InstanceId != receiptID {
				continue
			}
			if tags == 0 && row.Status != nil && (*row.Status == 0 || *row.Status == 1) {
				continue
			}
			if matches != 1 || tags != 1 || match.InstanceId != "" || (receiptID != "" && row.InstanceId != receiptID) {
				return tencentCacheClone{}, &provider.Failure{Kind: provider.InvalidResponse}
			}
			match = row
		}
		if len(seen) == total {
			return match, nil
		}
	}
}

func (c *Client) verifyTencentCacheCloneAccess(ctx context.Context, region, id, group string) (bool, error) {
	var security struct {
		InstanceSecurityGroupsDetail []struct {
			InstanceId           string
			SecurityGroupDetails []struct{ SecurityGroupId string }
		}
	}
	if err := c.tencentRestoreWindow(ctx, "redis", region, "DescribeInstanceSecurityGroup", "2018-04-12", struct{ InstanceIds []string }{[]string{id}}, &security); err != nil {
		return false, err
	}
	if len(security.InstanceSecurityGroupsDetail) != 1 || security.InstanceSecurityGroupsDetail[0].InstanceId != id {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	groups := security.InstanceSecurityGroupsDetail[0].SecurityGroupDetails
	if len(groups) != 1 || groups[0].SecurityGroupId != group {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	var ssl struct {
		SSLConfig      *bool
		FeatureSupport *bool
		Status         *int
	}
	if err := c.tencentRestoreWindow(ctx, "redis", region, "DescribeSSLStatus", "2018-04-12", struct{ InstanceId string }{id}, &ssl); err != nil {
		return false, err
	}
	if ssl.Status != nil && *ssl.Status == 1 {
		return false, nil
	}
	if ssl.SSLConfig == nil || !*ssl.SSLConfig || ssl.FeatureSupport == nil || !*ssl.FeatureSupport || ssl.Status == nil || *ssl.Status != 2 {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return true, nil
}
