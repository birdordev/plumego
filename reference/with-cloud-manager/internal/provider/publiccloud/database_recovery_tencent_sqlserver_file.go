package publiccloud

import (
	"context"
	"net/url"

	"with-cloud-manager/internal/provider"
)

type tencentSQLServerFileReplica struct {
	CrossRegion, CrossInternalAddr, CrossExternalAddr string
}

func (c *Client) checkTencentSQLServerRecoveryFile(ctx context.Context, region string, spec provider.DatabaseRecovery, point tencentSQLServerRecoveryPoint) error {
	name := spec.DatabaseNames[0]
	input := struct {
		InstanceId, GroupId, DatabaseName string
		Offset, Limit                     int
	}{InstanceId: spec.SourceID, GroupId: point.GroupId, DatabaseName: name, Limit: 2}
	var result struct {
		TotalCount  *int
		BackupFiles []struct {
			Id              int64
			Region          string
			DBs             []string
			CrossBackupAddr []tencentSQLServerFileReplica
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
	if spec.DestinationRegion != "" && !hasTencentSQLServerFileReplica(file.CrossBackupAddr, spec.DestinationRegion) {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}

func hasTencentSQLServerFileReplica(replicas []tencentSQLServerFileReplica, destination string) bool {
	if len(replicas) > provider.MaxDatabaseBackupReplicas {
		return false
	}
	matched := false
	for _, copy := range replicas {
		if copy.CrossRegion != destination {
			continue
		}
		if matched || (!validTencentSQLServerFileReplicaAddress(copy.CrossInternalAddr) && !validTencentSQLServerFileReplicaAddress(copy.CrossExternalAddr)) {
			return false
		}
		matched = true
	}
	return matched
}

func validTencentSQLServerFileReplicaAddress(value string) bool {
	// 仅校验厂商返回的副本位置格式。签名地址不离开此核验路径。
	address, err := url.Parse(value)
	return err == nil && (address.Scheme == "http" || address.Scheme == "https") &&
		address.Hostname() != "" && address.User == nil
}
