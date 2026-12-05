package publiccloud

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

type alibabaRecoveryInstance struct {
	alibabaRDSRow
	Category, ZoneId, VSwitchId, InstanceNetworkType, PayType string
	DBInstanceClass, DBInstanceStorageType, DBInstanceType    string
	DBInstanceStorage                                         int
	LockMode, TimeZone, Collation                             string
	SlaveZones                                                struct {
		SlaveZone []struct{ ZoneId string }
	}
	DeletionProtection *bool
}

func (c *Client) prepareAlibabaDatabaseRecovery(ctx context.Context, region string, spec provider.DatabaseRecovery, token string) (func(context.Context) (provider.LaunchReceipt, error), error) {
	engine := spec.RecoveryEngine()
	placements := c.profile.AlibabaDatabaseRecoveryPlacements
	switch engine {
	case "postgresql":
		placements = c.profile.AlibabaPostgresRecoveryPlacements
	case "sqlserver":
		placements = c.profile.AlibabaSQLServerRecoveryPlacements
	}
	if allowed, ok := placements[region]; !ok || allowed != spec.DatabaseRecoveryPlacement ||
		!launchTokenPattern.MatchString(token) {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	source, err := c.readAlibabaRDSInstance(ctx, region, spec.SourceID)
	if err != nil {
		return nil, err
	}
	if !source.matchesRecoveryEngine(spec) || source.DBInstanceStatus != "Running" || source.InstanceNetworkType != "VPC" ||
		!strings.HasPrefix(source.VpcId, "vpc-") || source.VpcId == spec.VPC || source.DBInstanceDescription == spec.Name ||
		source.DBInstanceClass != spec.Flavor || source.DBInstanceStorage <= 0 || source.DBInstanceStorage > spec.StorageGiB {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	if engine == "postgresql" && source.Category == "Basic" && spec.BackupID == "" {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	if spec.BackupID != "" {
		err = c.checkAlibabaRecoveryBackup(ctx, region, spec)
	} else {
		windows, readErr := c.alibabaRestoreWindow(ctx, region, spec.SourceID)
		err = checkRecoveryWindow(windows, spec.RestoreTime, readErr)
	}
	if err != nil {
		return nil, err
	}
	if engine == "postgresql" {
		if _, err := c.readAlibabaRecoveryEncryption(ctx, region, url.Values{"DBInstanceId": {spec.SourceID}}); err != nil {
			return nil, err
		}
	} else if _, err := c.readAlibabaRecoveryProtection(ctx, region, spec.SourceID); err != nil {
		return nil, err
	}
	if engine != "mysql" {
		if err := c.verifyAlibabaRecoverySwitch(ctx, region, spec.VPC, spec.Subnet, spec.Zone); err != nil {
			return nil, err
		}
	}
	if engine == "sqlserver" {
		if err := c.checkAlibabaSQLServerRecoveryDatabases(ctx, region, spec.SourceID); err != nil {
			return nil, err
		}
	}
	params := url.Values{
		"ClientToken": {token}, "RegionId": {region}, "DBInstanceId": {spec.SourceID},
		"DBInstanceDescription": {spec.Name},
		"InstanceNetworkType":   {"VPC"}, "VPCId": {spec.VPC}, "VSwitchId": {spec.Subnet}, "ZoneId": {spec.Zone},
		"PayType": {"Postpaid"}, "Category": {source.Category}, "DBInstanceClass": {spec.Flavor},
		"DBInstanceStorageType": {spec.StorageType}, "DBInstanceStorage": {strconv.Itoa(spec.StorageGiB)}, "DeletionProtection": {"true"},
	}
	if engine != "mysql" && source.Category == "HighAvailability" {
		params.Set("ZoneIdSlave1", spec.Zone)
		params.Set("VSwitchId", spec.Subnet+","+spec.Subnet)
	}
	if spec.BackupID != "" {
		params.Set("BackupId", spec.BackupID)
		if engine == "sqlserver" {
			params.Set("BackupType", "FullBackup")
		}
	} else {
		params.Set("RestoreTime", spec.RestoreTime.UTC().Format(time.RFC3339))
	}
	return func(ctx context.Context) (provider.LaunchReceipt, error) {
		var result struct{ DBInstanceId, RequestId string }
		if err := c.writeRequestClient().alibabaRDSRPC(ctx, region, "CloneDBInstance", params, &result); err != nil {
			return provider.LaunchReceipt{}, databaseRecoverySendError(err)
		}
		if !resourceID.MatchString(result.RequestId) || !provider.ValidDatabaseRecoveryInstanceID(c.name, engine, result.DBInstanceId) ||
			result.DBInstanceId == spec.SourceID {
			return provider.LaunchReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return provider.LaunchReceipt{RequestID: result.RequestId, ResourceID: result.DBInstanceId}, nil
	}, nil
}

func (c *Client) observeAlibabaDatabaseRecovery(ctx context.Context, region string, spec provider.DatabaseRecovery, id string) (provider.Object, error) {
	target, err := c.readAlibabaRDSInstance(ctx, region, id)
	if err != nil {
		return provider.Object{}, err
	}
	if target.DBInstanceStatus != "Running" {
		return provider.Object{}, nil
	}
	if !target.matchesRecoveryEngine(spec) || target.DBInstanceDescription != spec.Name ||
		target.PayType != "Postpaid" || target.InstanceNetworkType != "VPC" || target.VpcId != spec.VPC ||
		!target.matchesRecoveryZone(spec) ||
		target.DBInstanceClass != spec.Flavor || target.DBInstanceStorage != spec.StorageGiB ||
		target.DeletionProtection == nil || !*target.DeletionProtection {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	source, err := c.readAlibabaRDSInstance(ctx, region, spec.SourceID)
	if err != nil {
		return provider.Object{}, err
	}
	if !source.matchesRecoveryEngine(spec) || source.Category != target.Category || source.EngineVersion != target.EngineVersion {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if spec.RecoveryEngine() == "sqlserver" && (source.TimeZone != target.TimeZone || source.Collation != target.Collation) {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	targetProtection, err := c.readAlibabaRecoveryProtection(ctx, region, id)
	if err != nil {
		return provider.Object{}, err
	}
	if err := c.checkAlibabaRecoveryProtection(ctx, region, spec, targetProtection); err != nil {
		return provider.Object{}, err
	}
	return databaseObject(id, target.DBInstanceDescription, target.DBInstanceStatus, provider.AlibabaRDS, target.Engine, target.EngineVersion, target.VpcId)
}

func (c *Client) checkAlibabaRecoveryProtection(ctx context.Context, region string, spec provider.DatabaseRecovery, target alibabaRecoveryProtection) error {
	if spec.RecoveryEngine() != "mysql" {
		key, err := c.readAlibabaRecoveryEncryption(ctx, region, url.Values{"DBInstanceId": {spec.SourceID}})
		if err != nil {
			return err
		}
		if key != target.diskKey {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
		return nil
	}
	source, err := c.readAlibabaRecoveryProtection(ctx, region, spec.SourceID)
	if err != nil {
		return err
	}
	if target.diskKey != source.diskKey || !slices.Equal(target.whitelist, source.whitelist) {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	return nil
}

func (row alibabaRecoveryInstance) matchesRecoveryEngine(spec provider.DatabaseRecovery) bool {
	engine := spec.RecoveryEngine()
	if !strings.EqualFold(row.Engine, engine) || row.EngineVersion == "" ||
		row.DBInstanceType != "Primary" || row.DBInstanceStorageType != spec.StorageType {
		return false
	}
	if engine == "mysql" {
		return row.Category == "Basic"
	}
	if engine == "sqlserver" && (strings.TrimSpace(row.TimeZone) == "" || len(row.TimeZone) > 96 ||
		!nativeRecoveryVersion.MatchString(row.Collation)) {
		return false
	}
	return row.LockMode == "Unlock" && nativeRecoveryVersion.MatchString(row.EngineVersion) &&
		(row.Category == "Basic" || row.Category == "HighAvailability")
}

func (row alibabaRecoveryInstance) matchesRecoveryZone(spec provider.DatabaseRecovery) bool {
	if row.ZoneId != spec.Zone {
		return false
	}
	if row.Category != "HighAvailability" {
		return row.VSwitchId == spec.Subnet
	}
	slaves := row.SlaveZones.SlaveZone
	return len(slaves) == 1 && slaves[0].ZoneId == spec.Zone &&
		(row.VSwitchId == spec.Subnet || row.VSwitchId == spec.Subnet+","+spec.Subnet)
}

func (c *Client) readAlibabaRDSInstance(ctx context.Context, region, id string) (alibabaRecoveryInstance, error) {
	var result struct {
		Items struct{ DBInstanceAttribute []alibabaRecoveryInstance }
	}
	if err := c.alibabaRDSRPC(ctx, region, "DescribeDBInstanceAttribute", url.Values{"DBInstanceId": {id}}, &result); err != nil {
		return alibabaRecoveryInstance{}, err
	}
	rows := result.Items.DBInstanceAttribute
	if rows != nil && len(rows) == 0 {
		return alibabaRecoveryInstance{}, &provider.Failure{Kind: provider.Absent}
	}
	if len(rows) != 1 || rows[0].DBInstanceId != id || rows[0].RegionId != region || rows[0].DBInstanceStatus == "" {
		return alibabaRecoveryInstance{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return rows[0], nil
}

func (c *Client) alibabaRDSRPC(ctx context.Context, region, action string, params url.Values, dst any) error {
	var raw json.RawMessage
	if err := c.alibaba(ctx, alibabaRDSEndpoint(region), action, "2014-08-15", params, &raw); err != nil {
		return err
	}
	var envelope struct{ Code string }
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	if envelope.Code != "" {
		return c.codeFailure(envelope.Code)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	return nil
}
