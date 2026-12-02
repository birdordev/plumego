package publiccloud

import (
	"context"
	"encoding/json"
	"strings"

	"with-cloud-manager/internal/provider"
)

func (c *Client) prepareTencentDatabaseBackup(ctx context.Context, scope provider.Scope, target provider.DatabaseBackupCreate) (func(context.Context) (provider.DatabaseBackupReceipt, error), error) {
	if _, err := c.databaseBackupTimeZone(target.ID); err != nil {
		return nil, err
	}
	var service, version, action, method string
	var input any
	switch target.Engine {
	case "mysql":
		service, version, action = "cdb", "2017-03-20", "CreateBackup"
		source, err := c.readTencentRecoveryInstance(ctx, scope.Region, target.ID, "")
		if provider.IsFailure(err, provider.Absent) {
			return nil, &provider.Failure{Kind: provider.PreconditionFailed}
		}
		if err != nil {
			return nil, err
		}
		method = tencentMySQLManualBackupMethod(source.DeviceType)
		if source.Status == nil || *source.Status != 1 || source.TaskStatus == nil || *source.TaskStatus != 0 ||
			source.InstanceType == nil || *source.InstanceType != 1 || method == "" {
			return nil, &provider.Failure{Kind: provider.PreconditionFailed}
		}
		input = struct{ InstanceId, BackupMethod, ManualBackupName string }{target.ID, strings.ToLower(method), target.Marker}
	case "postgresql":
		service, version, action, method = "postgres", "2017-03-12", "CreateBaseBackup", "Physical"
		if err := c.checkTencentPostgresBackupSource(ctx, scope.Region, target.ID); err != nil {
			return nil, err
		}
		input = struct{ DBInstanceId, BackupMethod string }{target.ID, "physical"}
	case "sqlserver":
		service, version, action, method = "sqlserver", "2018-03-28", "CreateBackup", "Instance"
		if err := c.checkTencentSQLServerBackupSource(ctx, scope.Region, target.ID); err != nil {
			return nil, err
		}
		input = struct {
			InstanceId, BackupName    string
			Strategy, StorageStrategy int
		}{InstanceId: target.ID, BackupName: target.Marker}
	}
	body, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (provider.DatabaseBackupReceipt, error) {
		if err := c.beforeWrite(ctx); err != nil {
			return provider.DatabaseBackupReceipt{}, err
		}
		var result struct {
			RequestId, BaseBackupId string
			BackupId, FlowId        uint64
		}
		if err := c.tencent(ctx, service, scope.Region, action, version, body, &result); err != nil {
			return provider.DatabaseBackupReceipt{}, err
		}
		receipt := provider.DatabaseBackupReceipt{RequestID: result.RequestId, BackupID: result.BaseBackupId, Method: method}
		switch target.Engine {
		case "mysql":
			receipt.JobID = decimalBackupID(result.BackupId)
		case "sqlserver":
			receipt.JobID = decimalBackupID(result.FlowId)
		}
		if !resourceID.MatchString(receipt.RequestID) || !receipt.ValidFor(c.name, target.Engine) {
			return provider.DatabaseBackupReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return receipt, nil
	}, nil
}

func tencentMySQLManualBackupMethod(device string) string {
	switch device {
	case "UNIVERSAL", "EXCLUSIVE", "ECONOMICAL":
		return "Logical"
	case "BASIC", "BASIC_V2", "CLOUD_NATIVE_SINGLE_NODE", "CLOUD_NATIVE_CLUSTER", "CLOUD_NATIVE_CLUSTER_EXCLUSIVE", "CLOUD_NATIVE_CLUSTER_ULTRA":
		return "Snapshot"
	default:
		return ""
	}
}

type tencentDatabaseFilter struct {
	Name   string
	Values []string
}

func (c *Client) checkTencentPostgresBackupSource(ctx context.Context, region, id string) error {
	input := struct {
		Filters []tencentDatabaseFilter
		Limit   int
	}{[]tencentDatabaseFilter{{"db-instance-id", []string{id}}}, 2}
	var result struct {
		TotalCount    *int
		DBInstanceSet []struct {
			tencentPostgreSQLRow
			DBInstanceType string
		}
	}
	if err := c.tencentDatabasePage(ctx, "postgres", region, "2017-03-12", input, &result); err != nil {
		return err
	}
	if result.TotalCount == nil || *result.TotalCount != 1 || len(result.DBInstanceSet) != 1 {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	row := result.DBInstanceSet[0]
	if row.DBInstanceId != id || row.Region != region || row.DBEngine != "postgresql" ||
		row.DBInstanceType != "primary" || !databaseReady(provider.TencentPostgreSQL, row.DBInstanceStatus) {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}

func (c *Client) checkTencentSQLServerBackupSource(ctx context.Context, region, id string) error {
	input := struct {
		InstanceIdSet []string
		Limit         int
	}{[]string{id}, 2}
	var result struct {
		TotalCount  *int
		DBInstances []struct {
			tencentSQLServerRow
			InstanceType, BackupModel string
		}
	}
	if err := c.tencentDatabasePage(ctx, "sqlserver", region, "2018-03-28", input, &result); err != nil {
		return err
	}
	if result.TotalCount == nil || *result.TotalCount != 1 || len(result.DBInstances) != 1 {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	row := result.DBInstances[0]
	if row.InstanceId != id || row.Region != region || row.Status == nil || *row.Status != 2 ||
		(row.BackupModel != "master_pkg" && row.BackupModel != "slave_pkg") {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	switch row.InstanceType {
	case "HA", "SI", "cvmHA", "MultiHA", "cvmMultiHA":
		return nil
	default:
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
}
