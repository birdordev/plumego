package publiccloud

import (
	"context"
	"strconv"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c *Client) observeTencentSQLServerRecovery(ctx context.Context, region string, spec provider.DatabaseRecovery, token string, receipt provider.LaunchReceipt) (provider.Object, error) {
	flow, err := strconv.ParseInt(receipt.RequestID, 10, 64)
	if err != nil || flow <= 0 || receipt.ResourceID != spec.DestinationID || !launchTokenPattern.MatchString(token) {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	ready, err := c.checkTencentSQLServerRecoveryFlow(ctx, region, spec, flow)
	if err != nil || !ready {
		return provider.Object{}, err
	}
	target, err := c.checkTencentSQLServerRecoveryPlacement(ctx, region, spec, true)
	if err != nil {
		if provider.IsFailure(err, provider.CreationBlocked) {
			return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		return provider.Object{}, err
	}
	if target.InstanceId == "" {
		return provider.Object{}, nil
	}
	expected, err := c.tencentSQLServerExpectedRecoveryNames(ctx, region, spec, token)
	if err != nil {
		return provider.Object{}, err
	}
	targetRegion := spec.TargetRegion(region)
	actual, err := c.readTencentSQLServerRecoveryDatabases(ctx, targetRegion, spec.DestinationID)
	if err != nil {
		return provider.Object{}, err
	}
	if len(actual) != len(expected) {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	for _, name := range expected {
		if _, exists := actual[name.NewName]; !exists {
			return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
	}
	return target.asset(targetRegion, target.InstanceId, target.Name, provider.TencentSQLServer, "sqlserver", target.Version)
}

func (c *Client) tencentSQLServerExpectedRecoveryNames(ctx context.Context, region string, spec provider.DatabaseRecovery, token string) ([]tencentSQLServerRecoveryName, error) {
	if len(spec.DatabaseNames) != 0 {
		return tencentSQLServerSelectedRecoveryNames(spec, token), nil
	}
	point, err := c.tencentSQLServerRecoveryPoint(spec)
	if err != nil {
		return nil, err
	}
	return c.tencentSQLServerRecoveryNames(ctx, region, spec, token, point)
}

func (c *Client) checkTencentSQLServerRecoveryFlow(ctx context.Context, region string, spec provider.DatabaseRecovery, flow int64) (bool, error) {
	zone, err := c.databaseBackupTimeZone(spec.SourceID)
	if err != nil {
		return false, err
	}
	now := time.Now().In(zone)
	restoreType := 0
	if spec.BackupID != "" {
		restoreType = 1
	}
	targetRegion := spec.TargetRegion(region)
	input := struct {
		InstanceId, TargetRegion, StartTime, EndTime string
		FlowId                                       int64
		TargetType, RestoreType, Offset, Limit       int
	}{InstanceId: spec.SourceID, TargetRegion: targetRegion, StartTime: now.Add(-provider.DatabaseBackupWindow).Format(time.DateTime),
		EndTime: now.Format(time.DateTime), FlowId: flow, TargetType: 1, RestoreType: restoreType, Limit: 2}
	var result struct {
		TotalCount *int
		Tasks      []struct {
			TargetInstanceId, TargetRegion, RestoreTime string
			FlowId, RestoreId                           int64
			TargetType, RestoreType, Status             *int
		}
	}
	if err := c.tencentJSON(ctx, "sqlserver", region, "DescribeRestoreTask", tencentSQLServerVersion, input, &result); err != nil {
		return false, err
	}
	if result.TotalCount != nil && *result.TotalCount == 0 && len(result.Tasks) == 0 {
		return false, nil
	}
	if result.TotalCount == nil || *result.TotalCount != 1 || len(result.Tasks) != 1 {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	task := result.Tasks[0]
	if task.FlowId != flow || task.RestoreId <= 0 || task.TargetInstanceId != spec.DestinationID ||
		task.TargetRegion != targetRegion || task.TargetType == nil || *task.TargetType != 1 ||
		task.RestoreType == nil || *task.RestoreType != restoreType || task.Status == nil {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	switch *task.Status {
	case 0, 1:
		return false, nil
	case 2:
		if restoreType == 0 {
			stamp, err := backupTime(task.RestoreTime, zone)
			if err != nil || !stamp.Equal(spec.RestoreTime) {
				return false, &provider.Failure{Kind: provider.InvalidResponse}
			}
		}
		return true, nil
	default:
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
}

func (c *Client) readTencentSQLServerRecoveryDatabases(ctx context.Context, region, id string) (map[string]struct{}, error) {
	const limit, maximum = 100, 1000
	names := make(map[string]struct{})
	total := -1
	for page := 0; ; page++ {
		input := struct {
			InstanceIdSet        []string
			Offset, Limit        int
			OrderBy, OrderByType string
		}{[]string{id}, page, limit, "Name", "asc"}
		var result struct {
			TotalCount  *int
			DBInstances []struct {
				InstanceId string
				DBDetails  []struct {
					Name, InternalStatus, Encryption string
					Status                           *int
				}
			}
		}
		if err := c.tencentJSON(ctx, "sqlserver", region, "DescribeDatabases", tencentSQLServerVersion, input, &result); err != nil {
			return nil, err
		}
		if result.TotalCount == nil || *result.TotalCount < page*limit || *result.TotalCount > maximum ||
			(total >= 0 && *result.TotalCount != total) || result.DBInstances == nil {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		total = *result.TotalCount
		if total == 0 && len(result.DBInstances) == 0 {
			return names, nil
		}
		if len(result.DBInstances) != 1 || result.DBInstances[0].InstanceId != id || result.DBInstances[0].DBDetails == nil ||
			len(result.DBInstances[0].DBDetails) != min(limit, total-page*limit) {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		for _, db := range result.DBInstances[0].DBDetails {
			if _, duplicate := names[db.Name]; duplicate || db.Name == "" || len(db.Name) > 512 || db.Status == nil ||
				*db.Status != 2 || db.InternalStatus != "ONLINE" || db.Encryption != "disable" {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
			names[db.Name] = struct{}{}
		}
		if len(names) == total {
			return names, nil
		}
	}
}
