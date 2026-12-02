package publiccloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"with-cloud-manager/internal/provider"
)

const tencentSQLServerVersion = "2018-03-28"

type TencentSQLServerRecoveryTarget struct {
	Region        string `json:"region"`
	VPC           string `json:"vpc_id"`
	Subnet        string `json:"subnet_id"`
	SecurityGroup string `json:"security_group_id"`
}

func (target TencentSQLServerRecoveryTarget) valid() bool {
	return validLaunchID(target.VPC, "vpc-") && validLaunchID(target.Subnet, "subnet-") && validLaunchID(target.SecurityGroup, "sg-")
}

type tencentSQLServerRecoveryName struct{ OldName, NewName string }

func (c *Client) prepareTencentSQLServerRecovery(ctx context.Context, region string, spec provider.DatabaseRecovery, token string) (func(context.Context) (provider.LaunchReceipt, error), error) {
	if c.beforeWrite == nil || !launchTokenPattern.MatchString(token) {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	if _, err := c.checkTencentSQLServerRecoveryPlacement(ctx, region, spec, false); err != nil {
		return nil, err
	}
	backupID, err := strconv.ParseInt(spec.BackupID, 10, 64)
	if err != nil || backupID <= 0 {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	if err := c.checkTencentSQLServerRecoveryBackup(ctx, region, spec.SourceID, backupID); err != nil {
		return nil, err
	}
	names, err := c.tencentSQLServerRecoveryNames(ctx, region, spec, token, backupID)
	if err != nil {
		return nil, err
	}
	targetDBs, err := c.readTencentSQLServerRecoveryDatabases(ctx, region, spec.DestinationID)
	if err != nil {
		return nil, err
	}
	if len(targetDBs) != 0 {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	input := struct {
		InstanceId, TargetInstanceId string
		BackupId                     int64
		Type                         int
		RenameRestore                []tencentSQLServerRecoveryName
	}{spec.SourceID, spec.DestinationID, backupID, 1, names}
	return func(ctx context.Context) (provider.LaunchReceipt, error) {
		if err := c.beforeWrite(ctx); err != nil {
			return provider.LaunchReceipt{}, err
		}
		var result struct{ FlowId int64 }
		if err := c.tencentJSON(ctx, "sqlserver", region, "RestoreInstance", tencentSQLServerVersion, input, &result); err != nil || result.FlowId <= 0 {
			return provider.LaunchReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return provider.LaunchReceipt{RequestID: strconv.FormatInt(result.FlowId, 10), ResourceID: spec.DestinationID}, nil
	}, nil
}

func (c *Client) checkTencentSQLServerRecoveryBackup(ctx context.Context, region, source string, id int64) error {
	zone, err := c.databaseBackupTimeZone(source)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	query := databaseBackupQuery{id: source, region: region, start: now.Add(-provider.DatabaseBackupWindow), end: now, zone: zone}
	input := struct {
		InstanceId, StartTime, EndTime, BackupFormat string
		Offset, Limit, Strategy, Group, Type         int
		BackupId                                     int64
	}{
		InstanceId: source, StartTime: query.start.In(zone).Format(time.DateTime), EndTime: now.In(zone).Format(time.DateTime),
		BackupFormat: "pkg", Limit: 2, Group: 1, Type: 1, BackupId: id,
	}
	var result struct {
		TotalCount *int
		Backups    []sqlServerBackup
	}
	if err := c.tencentJSON(ctx, "sqlserver", region, "DescribeBackups", tencentSQLServerVersion, input, &result); err != nil {
		return err
	}
	if result.TotalCount == nil || *result.TotalCount != 1 || len(result.Backups) != 1 || result.Backups[0].Id != uint64(id) {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	backup, err := result.Backups[0].project(query)
	if err != nil {
		return err
	}
	if !backup.RecoveryEligible {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}

func (c *Client) tencentSQLServerRecoveryNames(ctx context.Context, region string, spec provider.DatabaseRecovery, token string, id int64) ([]tencentSQLServerRecoveryName, error) {
	input := struct {
		InstanceId, TargetInstanceId string
		BackupId                     int64
	}{spec.SourceID, spec.DestinationID, id}
	var result struct {
		TotalCount *int
		Details    []struct{ OldName string }
	}
	if err := c.tencentJSON(ctx, "sqlserver", region, "DescribeDBRestoreTime", tencentSQLServerVersion, input, &result); err != nil {
		return nil, err
	}
	if result.TotalCount == nil || *result.TotalCount < 1 || *result.TotalCount != len(result.Details) || *result.TotalCount > 1000 {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	names := make([]tencentSQLServerRecoveryName, 0, len(result.Details))
	seen := make(map[string]struct{}, len(result.Details))
	for _, db := range result.Details {
		if _, exists := seen[strings.ToLower(db.OldName)]; exists || strings.TrimSpace(db.OldName) == "" ||
			len(db.OldName) > 512 || strings.ContainsFunc(db.OldName, unicode.IsControl) {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		seen[strings.ToLower(db.OldName)] = struct{}{}
		hash := sha256.Sum256([]byte(db.OldName))
		names = append(names, tencentSQLServerRecoveryName{OldName: db.OldName, NewName: fmt.Sprintf("cmp_%s_%s", token, hex.EncodeToString(hash[:16]))})
	}
	return names, nil
}
