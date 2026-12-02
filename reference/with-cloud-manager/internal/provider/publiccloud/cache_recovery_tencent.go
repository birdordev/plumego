package publiccloud

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

const tencentCacheRecoveryTag = "plumego-cmp-cache-restore"

type TencentCacheRecoveryTarget struct {
	provider.CacheRecoveryPlacement
	Password string `json:"password"`
}

type tencentCacheTag struct{ TagKey, TagValue string }

type tencentCacheCloneRequest struct {
	InstanceId, BackupId, InstanceName, VpcId, SubnetId, Password string
	GoodsNum, ZoneId, BillingMode, Period                         int
	NoAuth, EnableSSL                                             bool
	SecurityGroupIdList                                           []string
	ResourceTags                                                  []tencentCacheTag
}

func (c *Client) prepareTencentCacheRecovery(ctx context.Context, scope provider.Scope, spec provider.CacheRecovery, token string) (func(context.Context) (provider.LaunchReceipt, error), error) {
	if err := c.checkTencentCacheRecoveryScope(scope, spec, token); err != nil {
		return nil, err
	}
	target, ok := c.profile.TencentCacheRecoveryTargets[scope.Region]
	if !ok || target.CacheRecoveryPlacement != spec.CacheRecoveryPlacement || c.beforeWrite == nil ||
		len(target.Password) < 8 || len(target.Password) > 30 || strings.HasPrefix(target.Password, "/") {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	source, err := c.observeCache(ctx, scope, spec.SourceID)
	if err != nil {
		return nil, err
	}
	if source.Cache == nil || source.Cache.Engine != "redis" || !cacheReady(provider.TencentRedis, source.Status) ||
		len(source.Links) != 1 || source.Links[0].Kind != provider.Network || source.Links[0].ID == spec.VPC || source.Name == spec.Name {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	if err := c.verifyTencentRecoveryBackup(ctx, scope.Region, spec); err != nil {
		return nil, err
	}
	zone, err := c.tencentCacheRecoveryZone(ctx, scope.Region, spec)
	if err != nil {
		return nil, err
	}
	input := tencentCacheCloneRequest{InstanceId: spec.SourceID, BackupId: spec.BackupID, InstanceName: spec.Name,
		VpcId: spec.VPC, SubnetId: spec.Subnet, Password: target.Password, GoodsNum: 1, ZoneId: zone, Period: 1, EnableSSL: true,
		SecurityGroupIdList: []string{spec.SecurityGroup}, ResourceTags: []tencentCacheTag{{tencentCacheRecoveryTag, cacheRecoveryMarker(scope, token)}}}
	body, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (provider.LaunchReceipt, error) {
		if err := c.beforeWrite(ctx); err != nil {
			return provider.LaunchReceipt{}, err
		}
		var result struct {
			InstanceIds []string
			RequestId   string
		}
		if err := c.tencent(ctx, "redis", scope.Region, "CloneInstances", "2018-04-12", body, &result); err != nil {
			return provider.LaunchReceipt{}, err
		}
		if !resourceID.MatchString(result.RequestId) || len(result.InstanceIds) != 1 ||
			result.InstanceIds[0] == spec.SourceID || !provider.ValidCacheBackupSource(provider.TencentCVM, result.InstanceIds[0]) {
			return provider.LaunchReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return provider.LaunchReceipt{RequestID: result.RequestId, ResourceID: result.InstanceIds[0]}, nil
	}, nil
}

func cacheRecoveryMarker(scope provider.Scope, token string) string {
	return sha([]byte(tencentCacheRecoveryTag + "\x00" + scope.RemoteIdentity + "\x00" + scope.Region + "\x00" + token))
}

func (c *Client) checkTencentCacheRecoveryScope(scope provider.Scope, spec provider.CacheRecovery, token string) error {
	if scope.Provider != c.name || scope.RemoteIdentity != c.identity {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	if scope.Kind != provider.CacheInstance || !spec.ValidFor(c.name) || !launchTokenPattern.MatchString(token) ||
		tencentCacheRegionID(scope.Region) == 0 || !strings.HasPrefix(spec.Zone, scope.Region+"-") {
		return &provider.Failure{Kind: provider.Unsupported}
	}
	return nil
}

func (c *Client) tencentCacheRecoveryZone(ctx context.Context, region string, spec provider.CacheRecovery) (int, error) {
	subnet, err := c.tencentLaunchSubnet(ctx, region, spec.Subnet)
	if err != nil {
		return 0, err
	}
	if subnet.VpcId != spec.VPC || subnet.Zone != spec.Zone {
		return 0, &provider.Failure{Kind: provider.CreationBlocked}
	}
	zones, err := c.readTencentZones(ctx, region)
	if err != nil {
		return 0, err
	}
	id := 0
	for _, zone := range zones {
		if zone.Zone == spec.Zone {
			number, err := strconv.Atoi(zone.ZoneId)
			if id != 0 || err != nil || number <= 0 || zone.ZoneState != "AVAILABLE" {
				return 0, &provider.Failure{Kind: provider.InvalidResponse}
			}
			id = number
		}
	}
	if id == 0 {
		return 0, &provider.Failure{Kind: provider.CreationBlocked}
	}
	return id, nil
}

func (c *Client) verifyTencentRecoveryBackup(ctx context.Context, region string, spec provider.CacheRecovery) error {
	now := time.Now().UTC()
	query := cacheBackupQuery{region: region, id: spec.SourceID, start: now.Add(-provider.CacheBackupWindow), end: now}
	total := -1
	seen := make(map[string]struct{})
	var found bool
	for offset := 0; ; offset += cacheBackupPageSize {
		page, err := c.readTencentCacheBackupPage(ctx, query, offset)
		if err != nil {
			return err
		}
		if page.TotalCount == nil || *page.TotalCount < offset || *page.TotalCount > provider.MaxCacheBackups ||
			(total != -1 && total != *page.TotalCount) || len(page.BackupSet) != min(cacheBackupPageSize, *page.TotalCount-offset) {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
		total = *page.TotalCount
		for _, row := range page.BackupSet {
			if _, duplicate := seen[row.BackupId]; duplicate || row.InstanceId != spec.SourceID || row.Region != region ||
				!provider.ValidCacheBackupID(provider.TencentCVM, row.BackupId) {
				return &provider.Failure{Kind: provider.InvalidResponse}
			}
			seen[row.BackupId] = struct{}{}
			if row.BackupId == spec.BackupID {
				if row.Status == nil || row.Locked == nil || *row.Locked != 0 || !validTencentCacheBackupStart(row.StartTime, query) || validateTencentCacheBackupReady(row) != nil {
					return &provider.Failure{Kind: provider.CreationBlocked}
				}
				found = true
			}
		}
		if len(seen) == total {
			break
		}
	}
	if !found {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}
