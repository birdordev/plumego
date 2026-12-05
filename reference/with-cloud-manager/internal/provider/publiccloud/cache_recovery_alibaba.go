package publiccloud

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"with-cloud-manager/internal/provider"
)

const alibabaCacheRecoveryTag = "plumego-cmp-cache-restore"

var alibabaCacheRecoveryClass = regexp.MustCompile(`^(redis|tair\.rdb)\.[a-z0-9][a-z0-9.]{0,110}$`)

type AlibabaCacheRecoveryTarget struct {
	provider.CacheRecoveryPlacement
	Password string `json:"password"`
}

func (t AlibabaCacheRecoveryTarget) valid() bool {
	return t.ValidAlibaba() && validCacheRecoveryPassword(t.Password)
}

func (c *Client) checkAlibabaCacheRecoveryScope(scope provider.Scope, spec provider.CacheRecovery, token string) error {
	if scope.Provider != c.name || scope.RemoteIdentity != c.identity {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	if scope.Kind != provider.CacheInstance || !slices.Contains(c.profile.Regions, scope.Region) ||
		!spec.ValidFor(c.name) || !launchTokenPattern.MatchString(token) {
		return &provider.Failure{Kind: provider.Unsupported}
	}
	return nil
}

func (c *Client) prepareAlibabaCacheRecovery(ctx context.Context, scope provider.Scope, spec provider.CacheRecovery, token string) (func(context.Context) (provider.LaunchReceipt, error), error) {
	if err := c.checkAlibabaCacheRecoveryScope(scope, spec, token); err != nil {
		return nil, err
	}
	target, allowed := c.profile.AlibabaCacheRecoveryTargets[scope.Region]
	if !allowed || target.CacheRecoveryPlacement != spec.CacheRecoveryPlacement || c.beforeWrite == nil {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	source, variant, err := c.alibabaCacheBackupSource(ctx, scope, spec.SourceID, "redis")
	if err != nil {
		return nil, err
	}
	action, instanceType, nodeType, err := alibabaCacheRecoveryShape(scope.Region, spec, source)
	if err != nil {
		return nil, err
	}
	backupValue := spec.BackupID
	var backupField string
	if variant == provider.AlibabaClassicCacheCluster && spec.BackupOperationID != "" {
		backupField = "BackupId"
		backupValue, err = c.verifyAlibabaClassicCacheRecoveryBatch(ctx, scope.Region, source.InstanceId, spec.ClassicBackup)
	} else if spec.BackupOperationID == "" {
		backupField, err = c.verifyAlibabaCacheRecoveryBackup(ctx, scope.Region, spec, source, variant)
	} else {
		err = &provider.Failure{Kind: provider.Unsupported}
	}
	if err != nil {
		return nil, err
	}
	if err := c.verifyAlibabaRecoverySwitch(ctx, scope.Region, spec.VPC, spec.Subnet, spec.Zone); err != nil {
		return nil, err
	}
	marker := alibabaCacheRestoreMarker(scope, token)
	fields := url.Values{
		"RegionId": {scope.Region}, "ZoneId": {spec.Zone}, "VpcId": {spec.VPC}, "VSwitchId": {spec.Subnet},
		"InstanceName": {spec.Name}, "InstanceType": {instanceType}, "InstanceClass": {source.InstanceClass},
		"EngineVersion": {source.EngineVersion}, "ChargeType": {"PostPaid"}, "Password": {target.Password},
		"SrcDBInstanceId": {spec.SourceID}, backupField: {backupValue},
		"Tag.1.Key": {alibabaCacheRecoveryTag}, "Tag.1.Value": {marker},
	}
	if action == "CreateTairInstance" {
		fields.Set("ShardType", nodeType)
		fields.Set("AutoPay", "true")
		fields.Set("ClientToken", token)
	} else {
		fields.Set("NetworkType", "VPC")
		fields.Set("NodeType", nodeType)
	}
	if variant == alibabaCacheCluster {
		fields.Set("ShardCount", strconv.Itoa(source.ShardCount))
	}
	return func(ctx context.Context) (provider.LaunchReceipt, error) {
		var result struct{ Code, InstanceId, RequestId string }
		if err := c.writeRequestClient().alibabaForm(ctx, alibabaCacheEndpoint(scope.Region), action, "2015-01-01", fields, &result); err != nil {
			return provider.LaunchReceipt{}, writeOutcomeUnknown(err)
		}
		if result.Code != "" || !resourceID.MatchString(result.RequestId) || result.InstanceId == spec.SourceID ||
			!provider.ValidCacheBackupSource(provider.AlibabaECS, result.InstanceId) {
			return provider.LaunchReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return provider.LaunchReceipt{RequestID: result.RequestId, ResourceID: result.InstanceId}, nil
	}, nil
}

func alibabaCacheRestoreMarker(scope provider.Scope, token string) string {
	return sha([]byte(alibabaCacheRecoveryTag + "\x00" + scope.Provider + "\x00" + scope.RemoteIdentity + "\x00" + scope.Region + "\x00" + token))
}

func alibabaCacheRecoveryShape(region string, spec provider.CacheRecovery, source alibabaCacheRow) (action, instanceType, nodeType string, err error) {
	if source.InstanceStatus != "Normal" || !strings.EqualFold(source.NetworkType, "VPC") ||
		!validLaunchID(source.VpcId, "vpc-") || source.VpcId == spec.VPC || source.InstanceName == spec.Name || source.CloudType != "" || source.GlobalInstanceId != "" ||
		!strings.HasPrefix(spec.Zone, region+"-") || source.Capacity <= 0 ||
		!alibabaCacheRecoveryClass.MatchString(source.InstanceClass) {
		return "", "", "", &provider.Failure{Kind: provider.CreationBlocked}
	}
	classic := source.ComputingType == "Machine"
	if source.NodeType != "MASTER_SLAVE" && source.NodeType != "STAND_ALONE" &&
		(!classic || (source.NodeType != "double" && source.NodeType != "single")) {
		return "", "", "", &provider.Failure{Kind: provider.Unsupported}
	}
	switch {
	case strings.EqualFold(source.InstanceType, "Redis") && strings.HasPrefix(source.InstanceClass, "redis.") &&
		((classic && slices.Contains([]string{"4.0", "5.0"}, source.EngineVersion)) ||
			(!classic && slices.Contains([]string{"5.0", "6.0", "7.0"}, source.EngineVersion))):
		return "CreateInstance", "Redis", source.NodeType, nil
	case !classic && strings.EqualFold(source.InstanceType, "Tair") && strings.HasPrefix(source.InstanceClass, "tair.rdb.") &&
		slices.Contains([]string{"5.0", "6.0", "7.0"}, source.EngineVersion):
		return "CreateTairInstance", "tair_rdb", source.NodeType, nil
	default:
		return "", "", "", &provider.Failure{Kind: provider.Unsupported}
	}
}
