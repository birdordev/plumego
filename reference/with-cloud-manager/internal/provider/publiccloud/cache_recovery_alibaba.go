package publiccloud

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"with-cloud-manager/internal/provider"
)

const alibabaCacheRecoveryTag = "plumego-cmp-cache-restore"

var alibabaCacheRecoveryClass = regexp.MustCompile(`^(redis|tair\.rdb)\.[a-z0-9][a-z0-9.]{0,110}$`)

type AlibabaCacheRecoveryTarget struct {
	provider.CacheRecoveryPlacement
	Password string `json:"password"`
}

func (t AlibabaCacheRecoveryTarget) valid() bool {
	return t.ValidAlibaba() && validAlibabaCachePassword(t.Password)
}

func validAlibabaCachePassword(password string) bool {
	if len(password) < 8 || len(password) > 32 {
		return false
	}
	var upper, lower, digit, special int
	for _, r := range password {
		switch {
		case r <= unicode.MaxASCII && unicode.IsUpper(r):
			upper = 1
		case r <= unicode.MaxASCII && unicode.IsLower(r):
			lower = 1
		case r >= '0' && r <= '9':
			digit = 1
		case strings.ContainsRune("!@#$%^&*()_+-=", r):
			special = 1
		default:
			return false
		}
	}
	return upper+lower+digit+special >= 3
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
	backupField, err := c.verifyAlibabaCacheRecoveryBackup(ctx, scope.Region, spec, source, variant)
	if err != nil {
		return nil, err
	}
	if err := c.verifyAlibabaCacheRecoverySwitch(ctx, scope.Region, spec); err != nil {
		return nil, err
	}
	marker := alibabaCacheRestoreMarker(scope, token)
	fields := url.Values{
		"RegionId": {scope.Region}, "ZoneId": {spec.Zone}, "VpcId": {spec.VPC}, "VSwitchId": {spec.Subnet},
		"InstanceName": {spec.Name}, "InstanceType": {instanceType}, "InstanceClass": {source.InstanceClass},
		"EngineVersion": {source.EngineVersion}, "ChargeType": {"PostPaid"}, "Password": {target.Password},
		"SrcDBInstanceId": {spec.SourceID}, backupField: {spec.BackupID},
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
		if err := c.beforeWrite(ctx); err != nil {
			return provider.LaunchReceipt{}, err
		}
		var result struct{ Code, InstanceId, RequestId string }
		err := c.alibabaForm(ctx, alibabaCacheEndpoint(scope.Region), action, "2015-01-01", fields, &result)
		if err != nil || result.Code != "" || !resourceID.MatchString(result.RequestId) || result.InstanceId == spec.SourceID ||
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

func (c *Client) verifyAlibabaCacheRecoverySwitch(ctx context.Context, region string, spec provider.CacheRecovery) error {
	params := url.Values{"RegionId": {region}, "VpcId": {spec.VPC}, "VSwitchId": {spec.Subnet},
		"VSwitchOwnerId": {c.profile.AccountID}, "PageNumber": {"1"}, "PageSize": {"10"}}
	var result struct {
		alibabaNumberedPage
		Code      string
		VSwitches struct {
			VSwitch []struct {
				VSwitchId, VpcId, ZoneId, RegionId, Status string
				OwnerId                                    json.Number
			}
		}
	}
	if err := c.alibaba(ctx, alibabaVPCHost(region), "DescribeVSwitches", "2016-04-28", params, &result); err != nil {
		return err
	}
	if result.Code != "" {
		return c.codeFailure(result.Code)
	}
	rows := result.VSwitches.VSwitch
	next, err := result.next(1, 10, len(rows))
	if err != nil || next != "" || len(rows) != 1 {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	row := rows[0]
	if row.OwnerId.String() != c.profile.AccountID || row.VSwitchId != spec.Subnet || row.VpcId != spec.VPC ||
		row.ZoneId != spec.Zone || (row.RegionId != "" && row.RegionId != region) || row.Status != "Available" {
		return &provider.Failure{Kind: provider.CreationBlocked}
	}
	return nil
}
