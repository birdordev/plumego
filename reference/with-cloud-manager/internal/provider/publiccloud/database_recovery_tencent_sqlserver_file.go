package publiccloud

import (
	"context"

	"with-cloud-manager/internal/provider"
)

func (c *Client) checkTencentSQLServerRecoveryFile(ctx context.Context, region, source, name string, point tencentSQLServerRecoveryPoint) error {
	input := struct {
		InstanceId, GroupId, DatabaseName string
		Offset, Limit                     int
	}{InstanceId: source, GroupId: point.GroupId, DatabaseName: name, Limit: 2}
	var result struct {
		TotalCount  *int
		BackupFiles []struct {
			Id     int64
			Region string
			DBs    []string
		}
	}
	if err := c.tencentJSON(ctx, "sqlserver", region, "DescribeBackupFiles", tencentSQLServerVersion, input, &result); err != nil {
		return err
	}
	if result.TotalCount == nil || *result.TotalCount != len(result.BackupFiles) || len(result.BackupFiles) > input.Limit {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	if len(result.BackupFiles) != 1 {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	file := result.BackupFiles[0]
	if file.Id != point.BackupId || file.Region != region || len(file.DBs) != 1 || file.DBs[0] != name {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}
