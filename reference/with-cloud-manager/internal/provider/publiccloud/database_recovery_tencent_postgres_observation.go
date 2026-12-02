package publiccloud

import (
	"context"
	"net/netip"

	"with-cloud-manager/internal/provider"
)

type tencentPostgresRecoveryInstance struct {
	tencentPostgreSQLRow
	SubnetId, Zone, PayType, DBInstanceClass, DBInstanceType, DBInstanceVersion string
	DBInstanceStorageType, DBKernelVersion, DBMajorVersion                      string
	DBInstanceCpu, DBInstanceMemory, DBInstanceStorage                          int
	ProjectId                                                                   *int
	DeletionProtection                                                          *bool
	DBNodeSet                                                                   []tencentPostgresRecoveryNode
	TagList                                                                     []struct{ TagKey, TagValue string }
	DBInstanceNetInfo                                                           []struct {
		Address, Ip, NetType, Status, VpcId, SubnetId, ProtocolType string
	}
}

func (row tencentPostgresRecoveryInstance) isPrimary() bool {
	return row.DBEngine == "postgresql" && row.DBInstanceType == "primary" && row.DBInstanceVersion == "standard" &&
		nativeRecoveryVersion.MatchString(row.DBMajorVersion) && nativeRecoveryVersion.MatchString(row.DBVersion) &&
		nativeRecoveryVersion.MatchString(row.DBKernelVersion) && row.ProjectId != nil && *row.ProjectId >= 0
}

func (c *Client) readTencentPostgresRecoveryInstance(ctx context.Context, region, id string) (tencentPostgresRecoveryInstance, error) {
	query := struct {
		Filters []tencentDatabaseFilter
		Limit   int
	}{[]tencentDatabaseFilter{{"db-instance-id", []string{id}}}, 2}
	var result struct {
		TotalCount    *int
		DBInstanceSet []tencentPostgresRecoveryInstance
	}
	if err := c.tencentDatabasePage(ctx, "postgres", region, tencentPostgresVersion, query, &result); err != nil {
		return tencentPostgresRecoveryInstance{}, err
	}
	if result.TotalCount != nil && *result.TotalCount == 0 && result.DBInstanceSet != nil && len(result.DBInstanceSet) == 0 {
		return tencentPostgresRecoveryInstance{}, &provider.Failure{Kind: provider.Absent}
	}
	if result.TotalCount == nil || *result.TotalCount != 1 || len(result.DBInstanceSet) != 1 {
		return tencentPostgresRecoveryInstance{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	row := result.DBInstanceSet[0]
	if row.DBInstanceId != id || row.Region != region {
		return tencentPostgresRecoveryInstance{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return row, nil
}

func (c *Client) checkTencentPostgresRecoveryEncryption(ctx context.Context, region, id string) error {
	var result struct{ EncryptionKeys []struct{} }
	if err := c.tencentJSON(ctx, "postgres", region, "DescribeEncryptionKeys", tencentPostgresVersion,
		struct{ DBInstanceId string }{id}, &result); err != nil {
		return err
	}
	if result.EncryptionKeys == nil || len(result.EncryptionKeys) != 0 {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}

func (c *Client) observeTencentPostgresRecovery(ctx context.Context, scope provider.Scope, spec provider.DatabaseRecovery, token string, receipt provider.LaunchReceipt) (provider.Object, error) {
	if !launchTokenPattern.MatchString(token) || !validTencentPostgresDeal(receipt.RequestID) ||
		!provider.ValidDatabaseRecoveryInstanceID(c.name, "postgresql", receipt.ResourceID) || receipt.ResourceID == spec.SourceID {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if confirmed, err := c.checkTencentPostgresRecoveryOrder(ctx, scope.Region, receipt); err != nil || !confirmed {
		return provider.Object{}, err
	}
	target, err := c.readTencentPostgresRecoveryInstance(ctx, scope.Region, receipt.ResourceID)
	if provider.IsFailure(err, provider.Absent) {
		return provider.Object{}, nil
	}
	if err != nil {
		return provider.Object{}, err
	}
	switch target.DBInstanceStatus {
	case "applying", "init", "initing", "job running", "cloning", "restoring":
		return provider.Object{}, nil
	case "running":
	default:
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	source, err := c.readTencentPostgresRecoveryInstance(ctx, scope.Region, spec.SourceID)
	if err != nil {
		return provider.Object{}, err
	}
	if !target.isPrimary() || !source.isPrimary() || *source.ProjectId != *target.ProjectId ||
		target.DBMajorVersion != source.DBMajorVersion || target.DBVersion != source.DBVersion ||
		target.DBKernelVersion != source.DBKernelVersion || !target.matchesPlacement(spec) ||
		!matchesTencentRecoveryTag(target.TagList, tencentPostgresRecoveryMarker(scope, spec, token)) {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if err := c.checkTencentPostgresRecoveryEncryption(ctx, scope.Region, target.DBInstanceId); err != nil {
		if provider.IsFailure(err, provider.CreationBlocked) {
			return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		return provider.Object{}, err
	}
	var security struct {
		SecurityGroupSet []struct{ SecurityGroupId string }
	}
	if err := c.tencentJSON(ctx, "postgres", scope.Region, "DescribeDBInstanceSecurityGroups", tencentPostgresVersion,
		struct{ DBInstanceId string }{target.DBInstanceId}, &security); err != nil {
		return provider.Object{}, err
	}
	if len(security.SecurityGroupSet) != 1 || security.SecurityGroupSet[0].SecurityGroupId != spec.SecurityGroup {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return databaseObject(target.DBInstanceId, target.DBInstanceName, target.DBInstanceStatus, provider.TencentPostgreSQL,
		target.DBEngine, target.DBVersion, target.VpcId)
}

func (c *Client) checkTencentPostgresRecoveryOrder(ctx context.Context, region string, receipt provider.LaunchReceipt) (bool, error) {
	var result struct {
		TotalCount *int
		Deals      []struct {
			DealName, OwnerUin string
			PayMode, Count     *int
			DBInstanceIdSet    []string
		}
	}
	if err := c.tencentJSON(ctx, "postgres", region, "DescribeOrders", tencentPostgresVersion,
		struct{ DealNames []string }{[]string{receipt.RequestID}}, &result); err != nil {
		return false, err
	}
	if result.TotalCount != nil && *result.TotalCount == 0 && result.Deals != nil && len(result.Deals) == 0 {
		return false, nil
	}
	if result.TotalCount == nil || *result.TotalCount != 1 || len(result.Deals) != 1 {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	deal := result.Deals[0]
	if deal.DealName != receipt.RequestID || deal.OwnerUin != c.identity || deal.PayMode == nil || *deal.PayMode != 0 ||
		deal.Count == nil || *deal.Count != 1 || len(deal.DBInstanceIdSet) != 1 || deal.DBInstanceIdSet[0] != receipt.ResourceID {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return true, nil
}

func (row tencentPostgresRecoveryInstance) matchesPlacement(spec provider.DatabaseRecovery) bool {
	if row.DBInstanceName != spec.Name || row.VpcId != spec.VPC || row.SubnetId != spec.Subnet || row.Zone != spec.Zone ||
		row.PayType != "postpaid" || row.DeletionProtection == nil || !*row.DeletionProtection ||
		row.DBInstanceClass != spec.Flavor || row.DBInstanceStorageType != spec.StorageType ||
		row.DBInstanceStorage != spec.StorageGiB || row.DBInstanceCpu != spec.CPU || row.DBInstanceMemory != spec.MemoryMiB/1024 {
		return false
	}
	if len(row.DBNodeSet) != 2 || row.DBNodeSet[0].Role == row.DBNodeSet[1].Role {
		return false
	}
	for _, node := range row.DBNodeSet {
		if (node.Role != "Primary" && node.Role != "Standby") || node.Zone != spec.Zone || node.DedicatedClusterId != "" {
			return false
		}
	}
	return row.hasPrivateEndpoint(spec)
}

func (row tencentPostgresRecoveryInstance) hasPrivateEndpoint(spec provider.DatabaseRecovery) bool {
	found := false
	for _, endpoint := range row.DBInstanceNetInfo {
		if endpoint.NetType == "public" && (endpoint.Status == "closed" || endpoint.Status == "initing") &&
			endpoint.Ip == "" && endpoint.Address == "" {
			continue
		}
		ip, err := netip.ParseAddr(endpoint.Ip)
		if endpoint.NetType != "private" || endpoint.Status != "opened" || endpoint.ProtocolType != "postgresql" ||
			endpoint.VpcId != spec.VPC || endpoint.SubnetId != spec.Subnet || err != nil || !ip.Unmap().IsPrivate() {
			return false
		}
		found = true
	}
	return found
}
