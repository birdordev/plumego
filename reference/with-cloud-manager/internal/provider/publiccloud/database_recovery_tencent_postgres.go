package publiccloud

import (
	"context"
	"time"

	"with-cloud-manager/internal/provider"
)

const tencentPostgresVersion = "2017-03-12"

type tencentPostgresRestorePoint struct {
	DBInstanceId       string
	BackupSetId        string `json:",omitempty"`
	RecoveryTargetTime string `json:",omitempty"`
}

type tencentPostgresRecoveryNode struct {
	Role, Zone         string
	DedicatedClusterId string `json:",omitempty"`
}

type tencentPostgresCloneRequest struct {
	tencentPostgresRestorePoint
	Name, SpecCode, VpcId, SubnetId, InstanceChargeType string
	Storage, Period, AutoRenewFlag, ProjectId           int
	SecurityGroupIds                                    []string
	DBNodeSet                                           []tencentPostgresRecoveryNode
	TagList                                             []struct{ TagKey, TagValue string }
	DeletionProtection                                  bool
}

func (c *Client) prepareTencentPostgresRecovery(ctx context.Context, scope provider.Scope, spec provider.DatabaseRecovery, token string) (func(context.Context) (provider.LaunchReceipt, error), error) {
	if configured, ok := c.profile.TencentPostgresRecoveryPlacements[scope.Region]; !ok ||
		configured != spec.DatabaseRecoveryPlacement || !launchTokenPattern.MatchString(token) {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	source, err := c.readTencentPostgresRecoveryInstance(ctx, scope.Region, spec.SourceID)
	if err != nil {
		return nil, err
	}
	if source.DBInstanceStatus != "running" || !source.isPrimary() || !validLaunchID(source.VpcId, "vpc-") ||
		source.VpcId == spec.VPC || source.DBInstanceName == spec.Name {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	if err := c.checkTencentPostgresRecoveryEncryption(ctx, scope.Region, spec.SourceID); err != nil {
		return nil, err
	}
	point := tencentPostgresRestorePoint{DBInstanceId: spec.SourceID, BackupSetId: spec.BackupID}
	if spec.BackupID != "" {
		err = c.checkTencentPostgresRecoveryBackup(ctx, scope.Region, spec)
	} else {
		windows, readErr := c.tencentPostgresRestoreWindow(ctx, scope.Region, spec.SourceID)
		err = checkRecoveryWindow(windows, spec.RestoreTime, readErr)
		point.RecoveryTargetTime = spec.RestoreTime.In(databaseBackupChinaZone).Format(time.DateTime)
	}
	if err != nil {
		return nil, err
	}
	if err := c.checkTencentPostgresCloneSpec(ctx, scope.Region, source.DBMajorVersion, point, spec.DatabaseRecoveryPlacement); err != nil {
		return nil, err
	}
	subnet, err := c.tencentLaunchSubnet(ctx, scope.Region, spec.Subnet)
	if err != nil {
		return nil, err
	}
	if subnet.VpcId != spec.VPC || subnet.Zone != spec.Zone {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	request := tencentPostgresCloneRequest{
		tencentPostgresRestorePoint: point, Name: spec.Name, SpecCode: spec.Flavor,
		VpcId: spec.VPC, SubnetId: spec.Subnet, InstanceChargeType: "POSTPAID_BY_HOUR",
		Storage: spec.StorageGiB, Period: 1, ProjectId: *source.ProjectId, DeletionProtection: true,
		SecurityGroupIds: []string{spec.SecurityGroup},
		DBNodeSet: []tencentPostgresRecoveryNode{
			{Role: "Primary", Zone: spec.Zone}, {Role: "Standby", Zone: spec.Zone},
		},
		TagList: []struct{ TagKey, TagValue string }{{tencentRecoveryTag, tencentPostgresRecoveryMarker(scope, spec, token)}},
	}
	return func(ctx context.Context) (provider.LaunchReceipt, error) {
		var result struct{ DealName, DBInstanceId, RequestId string }
		if err := c.writeRequestClient().tencentJSON(ctx, "postgres", scope.Region, "CloneDBInstance", tencentPostgresVersion, request, &result); err != nil {
			return provider.LaunchReceipt{}, databaseRecoverySendError(err)
		}
		if !validTencentPostgresDeal(result.DealName) || !resourceID.MatchString(result.RequestId) ||
			!provider.ValidDatabaseRecoveryInstanceID(c.name, "postgresql", result.DBInstanceId) || result.DBInstanceId == spec.SourceID {
			return provider.LaunchReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return provider.LaunchReceipt{RequestID: result.DealName, ResourceID: result.DBInstanceId}, nil
	}, nil
}

func tencentPostgresRecoveryMarker(scope provider.Scope, spec provider.DatabaseRecovery, token string) string {
	selection := spec.BackupID
	if selection == "" {
		selection = spec.RestoreTime.UTC().Format(time.RFC3339)
	}
	return tencentRecoveryMarker(scope, token, spec.SourceID+"\x00"+selection)
}

func validTencentPostgresDeal(deal string) bool {
	if len(deal) < 1 || len(deal) > 64 {
		return false
	}
	for _, digit := range deal {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return deal[0] != '0'
}

type tencentPostgresCloneClass struct {
	SpecCode                            string
	CPU, Memory, MinStorage, MaxStorage int
}

func (c *Client) checkTencentPostgresCloneSpec(ctx context.Context, region, majorVersion string, point tencentPostgresRestorePoint, placement provider.DatabaseRecoveryPlacement) error {
	var minimum struct {
		MinSpecCode string
		MinStorage  *int
	}
	if err := c.tencentJSON(ctx, "postgres", region, "DescribeCloneDBInstanceSpec", tencentPostgresVersion, point, &minimum); err != nil {
		return err
	}
	if minimum.MinStorage == nil || *minimum.MinStorage <= 0 || !nativeRecoveryVersion.MatchString(minimum.MinSpecCode) ||
		placement.StorageGiB < *minimum.MinStorage {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	var result struct{ ClassInfoSet []tencentPostgresCloneClass }
	query := struct{ Zone, DBEngine, DBMajorVersion, StorageType string }{placement.Zone, "postgresql", majorVersion, placement.StorageType}
	if err := c.tencentJSON(ctx, "postgres", region, "DescribeClasses", tencentPostgresVersion, query, &result); err != nil {
		return err
	}
	classes := make(map[string]tencentPostgresCloneClass, len(result.ClassInfoSet))
	for _, class := range result.ClassInfoSet {
		if class.SpecCode != minimum.MinSpecCode && class.SpecCode != placement.Flavor {
			continue
		}
		if _, found := classes[class.SpecCode]; found || class.CPU < 1 || class.Memory < 1 ||
			class.MinStorage < 1 || class.MaxStorage < class.MinStorage {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
		classes[class.SpecCode] = class
	}
	selected, available := classes[placement.Flavor]
	floor, known := classes[minimum.MinSpecCode]
	if !available || !known || selected.CPU < floor.CPU || selected.Memory < floor.Memory ||
		selected.CPU != placement.CPU || selected.Memory != placement.MemoryMiB ||
		placement.StorageGiB < selected.MinStorage || placement.StorageGiB > selected.MaxStorage {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}
