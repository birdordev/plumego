package publiccloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"with-cloud-manager/internal/provider"
)

const tencentSQLServerVersion = "2018-03-28"

type TencentSQLServerRecoveryTarget struct {
	Region             string   `json:"region"`
	VPC                string   `json:"vpc_id"`
	Subnet             string   `json:"subnet_id"`
	SecurityGroup      string   `json:"security_group_id"`
	CrossRegionSources []string `json:"cross_region_sources,omitempty"`
}

func (target TencentSQLServerRecoveryTarget) valid() bool {
	return validLaunchID(target.VPC, "vpc-") && validLaunchID(target.Subnet, "subnet-") && validLaunchID(target.SecurityGroup, "sg-")
}

type tencentSQLServerRecoveryName struct{ OldName, NewName string }

type tencentSQLServerRecoveryPoint struct {
	BackupId int64  `json:",omitempty"`
	GroupId  string `json:",omitempty"`
	Time     string `json:",omitempty"`
}

func (c *Client) tencentSQLServerRecoveryPoint(spec provider.DatabaseRecovery) (tencentSQLServerRecoveryPoint, error) {
	if spec.BackupID != "" {
		group, idString := "", spec.BackupID
		if spec.BackupFileID != "" {
			group, idString = provider.TencentSQLServerBackupGroupID(spec.BackupID), spec.BackupFileID
		}
		id, err := strconv.ParseInt(idString, 10, 64)
		if err != nil || id <= 0 {
			return tencentSQLServerRecoveryPoint{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		return tencentSQLServerRecoveryPoint{BackupId: id, GroupId: group}, nil
	}
	stamp, err := c.tencentRecoveryTime(spec)
	return tencentSQLServerRecoveryPoint{Time: stamp}, err
}

func (c *Client) prepareTencentSQLServerRecovery(ctx context.Context, region string, spec provider.DatabaseRecovery, token string) (func(context.Context) (provider.LaunchReceipt, error), error) {
	if c.beforeWrite == nil || !launchTokenPattern.MatchString(token) {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	if _, err := c.checkTencentSQLServerRecoveryPlacement(ctx, region, spec, false); err != nil {
		return nil, err
	}
	point, err := c.tencentSQLServerRecoveryPoint(spec)
	if err != nil {
		return nil, err
	}
	switch {
	case point.GroupId != "":
		err = c.checkTencentSQLServerRecoveryFile(ctx, region, spec.SourceID, spec.DatabaseNames[0], point)
	case point.BackupId != 0:
		err = c.checkTencentSQLServerRecoveryBackup(ctx, region, spec, point.BackupId)
	default:
		windows, readErr := c.readTencentSQLServerRestoreWindow(ctx, region, spec.SourceID, spec.DestinationID)
		err = checkRecoveryWindow(windows, spec.RestoreTime, readErr)
	}
	if err != nil {
		return nil, err
	}
	var names []tencentSQLServerRecoveryName
	if point.GroupId != "" {
		names = tencentSQLServerSelectedRecoveryNames(spec, token)
	} else {
		names, err = c.tencentSQLServerRecoveryNames(ctx, region, spec, token, point)
		if err != nil {
			return nil, err
		}
	}
	targetDBs, err := c.readTencentSQLServerRecoveryDatabases(ctx, spec.TargetRegion(region), spec.DestinationID)
	if err != nil {
		return nil, err
	}
	if len(targetDBs) != 0 {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	action := "RestoreInstance"
	var databases []string
	if point.Time != "" {
		action = "RollbackInstance"
		if len(spec.DatabaseNames) != 0 {
			databases = make([]string, len(names))
			for i, name := range names {
				databases[i] = name.OldName
			}
		} else {
			databases, err = c.checkTencentSQLServerPointDatabaseSet(ctx, region, spec.SourceID, names)
			if err != nil {
				return nil, err
			}
		}
	}
	input := struct {
		tencentSQLServerRecoveryPoint
		InstanceId, TargetInstanceId string
		Type                         int
		DBs                          []string `json:",omitempty"`
		RenameRestore                []tencentSQLServerRecoveryName
	}{point, spec.SourceID, spec.DestinationID, 1, databases, names}
	return func(ctx context.Context) (provider.LaunchReceipt, error) {
		if err := c.beforeWrite(ctx); err != nil {
			return provider.LaunchReceipt{}, err
		}
		var result struct{ FlowId int64 }
		if err := c.tencentJSON(ctx, "sqlserver", region, action, tencentSQLServerVersion, input, &result); err != nil || result.FlowId <= 0 {
			return provider.LaunchReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return provider.LaunchReceipt{RequestID: strconv.FormatInt(result.FlowId, 10), ResourceID: spec.DestinationID}, nil
	}, nil
}

func (c *Client) checkTencentSQLServerPointDatabaseSet(ctx context.Context, region, source string, names []tencentSQLServerRecoveryName) ([]string, error) {
	rows, err := c.readTencentSQLServerRecoveryDatabases(ctx, region, source)
	if err != nil {
		return nil, err
	}
	if len(rows) != len(names) {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	databases := make([]string, len(names))
	for i, name := range names {
		if _, exists := rows[name.OldName]; !exists {
			return nil, &provider.Failure{Kind: provider.CreationBlocked}
		}
		databases[i] = name.OldName
	}
	return databases, nil
}

func (c *Client) checkTencentSQLServerRecoveryBackup(ctx context.Context, region string, spec provider.DatabaseRecovery, id int64) error {
	source := spec.SourceID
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
	if spec.DestinationRegion != "" && !slices.ContainsFunc(backup.Replicas, func(replica provider.DatabaseBackupReplica) bool {
		return replica.Region == spec.DestinationRegion && replica.Status == "ready"
	}) {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}

func (c *Client) tencentSQLServerRecoveryNames(ctx context.Context, region string, spec provider.DatabaseRecovery, token string, point tencentSQLServerRecoveryPoint) ([]tencentSQLServerRecoveryName, error) {
	input := struct {
		tencentSQLServerRecoveryPoint
		InstanceId, TargetInstanceId string
	}{point, spec.SourceID, spec.DestinationID}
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
	oldNames := make([]string, 0, len(result.Details))
	seen := make(map[string]struct{}, len(result.Details))
	for _, db := range result.Details {
		if _, exists := seen[strings.ToLower(db.OldName)]; exists || strings.TrimSpace(db.OldName) == "" ||
			len(db.OldName) > 512 || strings.ContainsFunc(db.OldName, unicode.IsControl) {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		seen[strings.ToLower(db.OldName)] = struct{}{}
		oldNames = append(oldNames, db.OldName)
	}
	if len(spec.DatabaseNames) != 0 {
		for _, name := range spec.DatabaseNames {
			if !slices.Contains(oldNames, name) {
				return nil, &provider.Failure{Kind: provider.CreationBlocked}
			}
		}
		return tencentSQLServerSelectedRecoveryNames(spec, token), nil
	}
	if spec.DestinationRegion != "" {
		return tencentSQLServerBoundRecoveryNames(spec, token, oldNames), nil
	}
	size := 16
	if point.Time != "" {
		slices.Sort(oldNames)
		// 目标库名绑定同一时刻的完整清单。清单变化时，已有库名无法匹配新清单。
		digest := sha256.Sum256([]byte(spec.RestoreTime.UTC().Format(time.RFC3339) + "\x00" + strings.Join(oldNames, "\x00")))
		token += "_" + hex.EncodeToString(digest[:16])
		size = 12
	}
	return tencentSQLServerRenamePlan(oldNames, token, size), nil
}

func tencentSQLServerSelectedRecoveryNames(spec provider.DatabaseRecovery, token string) []tencentSQLServerRecoveryName {
	return tencentSQLServerBoundRecoveryNames(spec, token, slices.Clone(spec.DatabaseNames))
}

func tencentSQLServerBoundRecoveryNames(spec provider.DatabaseRecovery, token string, oldNames []string) []tencentSQLServerRecoveryName {
	slices.Sort(oldNames)
	source := "backup:" + spec.BackupID
	if spec.BackupFileID != "" {
		source = "file:" + spec.BackupID + ":" + spec.BackupFileID
	} else if spec.BackupID == "" {
		source = "time:" + spec.RestoreTime.UTC().Format(time.RFC3339)
	}
	if spec.DestinationRegion != "" {
		source += ":target:" + spec.DestinationRegion
	}
	digest := sha256.Sum256([]byte(source + "\x00" + strings.Join(oldNames, "\x00")))
	token += "_" + hex.EncodeToString(digest[:16])
	return tencentSQLServerRenamePlan(oldNames, token, 12)
}

func tencentSQLServerRenamePlan(oldNames []string, token string, hashBytes int) []tencentSQLServerRecoveryName {
	names := make([]tencentSQLServerRecoveryName, len(oldNames))
	for i, name := range oldNames {
		hash := sha256.Sum256([]byte(name))
		names[i] = tencentSQLServerRecoveryName{OldName: name, NewName: fmt.Sprintf("cmp_%s_%s", token, hex.EncodeToString(hash[:hashBytes]))}
	}
	return names
}
