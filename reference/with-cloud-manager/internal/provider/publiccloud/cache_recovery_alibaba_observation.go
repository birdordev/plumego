package publiccloud

import (
	"context"
	"encoding/json"
	"net/netip"
	"net/url"

	"with-cloud-manager/internal/provider"
)

func (c *Client) observeAlibabaCacheRecovery(ctx context.Context, scope provider.Scope, spec provider.CacheRecovery, token string, receipt provider.LaunchReceipt) (provider.Object, error) {
	if err := c.checkAlibabaCacheRecoveryScope(scope, spec, token); err != nil {
		return provider.Object{}, err
	}
	marker := alibabaCacheRestoreMarker(scope, token)
	rows, total, err := c.readAlibabaCacheRows(ctx, scope.Region, 0, "", alibabaCacheRecoveryTag, marker)
	if err != nil {
		return provider.Object{}, err
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if total == nil || *total != len(rows) || len(rows) > 1 {
		return provider.Object{}, invalid
	}
	if len(rows) == 0 {
		return provider.Object{}, nil
	}
	row := rows[0]
	if row.InstanceId == spec.SourceID || !provider.ValidCacheBackupSource(provider.AlibabaECS, row.InstanceId) ||
		(receipt.ResourceID != "" && row.InstanceId != receipt.ResourceID) || row.RegionId != scope.Region {
		return provider.Object{}, invalid
	}
	switch row.InstanceStatus {
	case "Creating", "BackupRecovering", "Changing":
		return provider.Object{}, nil
	case "Normal":
	default:
		return provider.Object{}, invalid
	}
	if row.InstanceName != spec.Name || !matchingTag(row.Tags.Tag, alibabaCacheRecoveryTag, marker) ||
		row.ChargeType != "PostPaid" || row.NetworkType != "VPC" || row.VpcId != spec.VPC ||
		row.VSwitchId != spec.Subnet || row.ZoneId != spec.Zone || row.SecondaryZoneId != "" || row.CloudType != "" || row.GlobalInstanceId != "" {
		return provider.Object{}, invalid
	}
	source, variant, err := c.alibabaCacheBackupSource(ctx, scope, spec.SourceID, "redis")
	if err != nil {
		return provider.Object{}, err
	}
	if row.engine() != "redis" || row.InstanceType != source.InstanceType || row.EngineVersion != source.EngineVersion ||
		row.InstanceClass != source.InstanceClass || row.Capacity != source.Capacity || row.ArchitectureType != source.ArchitectureType ||
		row.ComputingType != source.ComputingType || row.NodeType != source.NodeType || row.ShardCount != source.ShardCount ||
		source.VpcId == spec.VPC {
		return provider.Object{}, invalid
	}
	if spec.BackupOperationID != "" {
		if variant != provider.AlibabaClassicCacheCluster || spec.ClassicBackup == nil || !spec.ClassicBackup.Valid() {
			return provider.Object{}, invalid
		}
		if err := c.verifyAlibabaClassicCacheCloneTopology(ctx, scope.Region, source.InstanceId, row.InstanceId, len(spec.ClassicBackup.Files)); err != nil {
			return provider.Object{}, err
		}
	}
	if err := c.verifyAlibabaCacheRecoveryIsolation(ctx, scope.Region, spec, row.InstanceId, row.ComputingType == "Machine"); err != nil {
		return provider.Object{}, err
	}
	return cacheObject(row.InstanceId, row.InstanceName, row.InstanceStatus, provider.AlibabaTair, "redis",
		row.EngineVersion, row.VpcId, float64(row.Capacity))
}

func (c *Client) verifyAlibabaCacheRecoveryIsolation(ctx context.Context, region string, spec provider.CacheRecovery, target string, classic bool) error {
	params := url.Values{"InstanceId": {target}}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	var attrs struct {
		Code      string
		Instances struct {
			DBInstanceAttribute []struct{ InstanceId, RegionId, VpcAuthMode string }
		}
	}
	if err := c.alibaba(ctx, alibabaCacheEndpoint(region), "DescribeInstanceAttribute", "2015-01-01", params, &attrs); err != nil {
		return err
	}
	if attrs.Code != "" {
		return c.codeFailure(attrs.Code)
	}
	rows := attrs.Instances.DBInstanceAttribute
	if len(rows) != 1 || rows[0].InstanceId != target || rows[0].RegionId != region || rows[0].VpcAuthMode != "Open" {
		return invalid
	}
	var network struct {
		Code, InstanceNetworkType string
		NetInfoItems              struct {
			InstanceNetInfo []struct{ IPType, DBInstanceNetType, VPCId, VSwitchId, IPAddress string }
		}
	}
	if err := c.alibaba(ctx, alibabaCacheEndpoint(region), "DescribeDBInstanceNetInfo", "2015-01-01", params, &network); err != nil {
		return err
	}
	if network.Code != "" {
		return c.codeFailure(network.Code)
	}
	if network.InstanceNetworkType != "VPC" || len(network.NetInfoItems.InstanceNetInfo) == 0 {
		return invalid
	}
	for _, endpoint := range network.NetInfoItems.InstanceNetInfo {
		ip, err := netip.ParseAddr(endpoint.IPAddress)
		if endpoint.IPType != "Private" || endpoint.DBInstanceNetType != "2" || endpoint.VPCId != spec.VPC ||
			endpoint.VSwitchId != spec.Subnet || err != nil || !ip.IsPrivate() {
			return invalid
		}
	}
	return c.verifyAlibabaCacheRecoveryACL(ctx, region, target, params, classic)
}

func (c *Client) verifyAlibabaCacheRecoveryACL(ctx context.Context, region, target string, params url.Values, classic bool) error {
	host := alibabaCacheEndpoint(region)
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	var whitelist struct {
		Code             string
		SecurityIpGroups struct {
			SecurityIpGroup []struct{ SecurityIpGroupName, SecurityIpGroupAttribute, SecurityIpList string }
		}
	}
	if err := c.alibaba(ctx, host, "DescribeSecurityIps", "2015-01-01", params, &whitelist); err != nil {
		return err
	}
	if whitelist.Code != "" {
		return c.codeFailure(whitelist.Code)
	}
	groups := whitelist.SecurityIpGroups.SecurityIpGroup
	if len(groups) != 1 || groups[0].SecurityIpGroupName != "default" || groups[0].SecurityIpGroupAttribute != "" ||
		(groups[0].SecurityIpList != "127.0.0.1" && groups[0].SecurityIpList != "127.0.0.1/32") {
		return invalid
	}

	var securityGroups struct {
		Code  string
		Items struct{ EcsSecurityGroupRelation []json.RawMessage }
	}
	if err := c.alibaba(ctx, host, "DescribeSecurityGroupConfiguration", "2015-01-01", params, &securityGroups); err != nil {
		return err
	}
	if securityGroups.Code != "" {
		return c.codeFailure(securityGroups.Code)
	}
	if securityGroups.Items.EcsSecurityGroupRelation == nil || len(securityGroups.Items.EcsSecurityGroupRelation) != 0 {
		return invalid
	}
	if classic {
		return nil
	}
	var templates struct {
		Code, DBClusterId        string
		GlobalSecurityIPGroupRel []json.RawMessage
	}
	if err := c.alibaba(ctx, host, "DescribeGlobalSecurityIPGroupRelation", "2015-01-01",
		url.Values{"RegionId": {region}, "DBClusterId": {target}}, &templates); err != nil {
		return err
	}
	if templates.Code != "" {
		return c.codeFailure(templates.Code)
	}
	if templates.DBClusterId != target || templates.GlobalSecurityIPGroupRel == nil || len(templates.GlobalSecurityIPGroupRel) != 0 {
		return invalid
	}
	return nil
}
