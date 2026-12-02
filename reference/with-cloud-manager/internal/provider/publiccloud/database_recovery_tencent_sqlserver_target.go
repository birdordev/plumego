package publiccloud

import (
	"context"
	"net/netip"
	"slices"

	"with-cloud-manager/internal/provider"
)

type tencentSQLServerRecoveryInstance struct {
	tencentSQLServerRow
	UniqSubnetId, Zone, Type, VersionName, InstanceType, ROFlag, SubFlag, Vip string
	CrossBackupEnabled                                                        string
	CrossRegions                                                              []string
	Storage, Model                                                            int
}

func (row tencentSQLServerRecoveryInstance) ready() bool {
	ip, err := netip.ParseAddr(row.Vip)
	return row.Status != nil && *row.Status == 2 && row.Storage > 0 && (row.Model == 1 || row.Model == 2) &&
		(row.InstanceType == "SI" || row.InstanceType == "HA" || row.InstanceType == "cvmHA") &&
		row.ROFlag == "" && row.SubFlag == "" && nativeRecoveryVersion.MatchString(row.Type) &&
		nativeRecoveryVersion.MatchString(row.Version) && row.VersionName != "" && len(row.VersionName) <= 128 &&
		validLaunchID(row.UniqVpcId, "vpc-") && err == nil && ip.IsPrivate()
}

func (c *Client) checkTencentSQLServerRecoveryPlacement(ctx context.Context, region string, spec provider.DatabaseRecovery, observing bool) (tencentSQLServerRecoveryInstance, error) {
	allowed, ok := c.profile.TencentSQLServerRecoveryTargets[spec.DestinationID]
	targetRegion := spec.TargetRegion(region)
	if !ok || allowed.Region != targetRegion || (region != targetRegion && !slices.Contains(allowed.CrossRegionSources, region)) {
		return tencentSQLServerRecoveryInstance{}, &provider.Failure{Kind: provider.CreationBlocked}
	}
	source, err := c.readTencentSQLServerRecoveryInstance(ctx, region, spec.SourceID)
	if err != nil {
		return tencentSQLServerRecoveryInstance{}, err
	}
	if !observing && region != targetRegion && !spec.RestoreTime.IsZero() &&
		(source.CrossBackupEnabled != "enable" || !slices.Contains(source.CrossRegions, targetRegion)) {
		return tencentSQLServerRecoveryInstance{}, &provider.Failure{Kind: provider.CreationBlocked}
	}
	target, err := c.readTencentSQLServerRecoveryInstance(ctx, targetRegion, spec.DestinationID)
	if err != nil {
		return tencentSQLServerRecoveryInstance{}, err
	}
	if observing && target.Status != nil && *target.Status == 7 {
		return tencentSQLServerRecoveryInstance{}, nil
	}
	if !source.ready() || !target.ready() || source.Version != target.Version || source.VersionName != target.VersionName ||
		source.Type != target.Type || source.Model != target.Model || source.InstanceType != target.InstanceType ||
		source.Storage > target.Storage || source.UniqVpcId == target.UniqVpcId ||
		target.UniqVpcId != allowed.VPC || target.UniqSubnetId != allowed.Subnet {
		return tencentSQLServerRecoveryInstance{}, &provider.Failure{Kind: provider.CreationBlocked}
	}
	subnet, err := c.tencentLaunchSubnet(ctx, targetRegion, allowed.Subnet)
	if err != nil {
		return tencentSQLServerRecoveryInstance{}, err
	}
	if subnet.VpcId != allowed.VPC || subnet.Zone != target.Zone {
		return tencentSQLServerRecoveryInstance{}, &provider.Failure{Kind: provider.CreationBlocked}
	}
	if err := c.checkTencentSQLServerRecoveryEncryption(ctx, region, spec.SourceID); err != nil {
		return tencentSQLServerRecoveryInstance{}, err
	}
	if err := c.checkTencentSQLServerRecoveryEncryption(ctx, targetRegion, spec.DestinationID); err != nil {
		return tencentSQLServerRecoveryInstance{}, err
	}
	if err := c.checkTencentSQLServerRecoverySecurity(ctx, targetRegion, spec.DestinationID, allowed.SecurityGroup); err != nil {
		return tencentSQLServerRecoveryInstance{}, err
	}
	return target, nil
}

func (c *Client) readTencentSQLServerRecoveryInstance(ctx context.Context, region, id string) (tencentSQLServerRecoveryInstance, error) {
	input := struct {
		Offset, Limit int
		InstanceIdSet []string
	}{Limit: 2, InstanceIdSet: []string{id}}
	var result struct {
		TotalCount  *int
		DBInstances []tencentSQLServerRecoveryInstance
	}
	if err := c.tencentDatabasePage(ctx, "sqlserver", region, tencentSQLServerVersion, input, &result); err != nil {
		return tencentSQLServerRecoveryInstance{}, err
	}
	if result.TotalCount == nil || *result.TotalCount != 1 || len(result.DBInstances) != 1 ||
		result.DBInstances[0].InstanceId != id || result.DBInstances[0].Region != region {
		return tencentSQLServerRecoveryInstance{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return result.DBInstances[0], nil
}

func (c *Client) checkTencentSQLServerRecoveryEncryption(ctx context.Context, region, id string) error {
	var result struct {
		InstanceId        string
		IsDiskEncryptFlag *int
		TDEConfig         struct{ Encryption string }
	}
	if err := c.tencentJSON(ctx, "sqlserver", region, "DescribeDBInstancesAttribute", tencentSQLServerVersion, struct{ InstanceId string }{id}, &result); err != nil {
		return err
	}
	if result.InstanceId != id || result.IsDiskEncryptFlag == nil || *result.IsDiskEncryptFlag != 0 || result.TDEConfig.Encryption != "disable" {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}

func (c *Client) checkTencentSQLServerRecoverySecurity(ctx context.Context, region, id, group string) error {
	var result struct {
		SecurityGroupSet []struct {
			SecurityGroupId string
			InboundSet      []struct{ Action, Dir string }
		}
	}
	if err := c.tencentJSON(ctx, "sqlserver", region, "DescribeDBSecurityGroups", tencentSQLServerVersion, struct{ InstanceId string }{id}, &result); err != nil {
		return err
	}
	if len(result.SecurityGroupSet) != 1 || result.SecurityGroupSet[0].SecurityGroupId != group || result.SecurityGroupSet[0].InboundSet == nil {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	for _, rule := range result.SecurityGroupSet[0].InboundSet {
		if rule.Dir != "INPUT" || rule.Action != "DROP" {
			return &provider.Failure{Kind: provider.CreationBlocked}
		}
	}
	return nil
}
