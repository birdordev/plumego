package publiccloud

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"with-cloud-manager/internal/provider"
)

type alibabaCacheRow struct {
	InstanceId, InstanceName, InstanceStatus, InstanceType, EngineVersion, RegionId, VpcId string
	InstanceClass, ChargeType, NetworkType, ZoneId, VSwitchId, NodeType, SecondaryZoneId   string
	CloudType, GlobalInstanceId                                                            string
	ShardCount                                                                             int
	Tags                                                                                   struct{ Tag []*tag }
	ArchitectureType, ComputingType                                                        string
	Capacity                                                                               int64
}

func (c *Client) alibabaCaches(ctx context.Context, region string, offset int, id string) ([]provider.Object, *int, error) {
	rows, total, err := c.alibabaCacheRows(ctx, region, offset, id)
	if err != nil {
		return nil, nil, err
	}
	return projectRegionalInstances(rows, total, func(row alibabaCacheRow) (provider.Object, error) {
		if row.RegionId != region {
			return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		return cacheObject(row.InstanceId, row.InstanceName, row.InstanceStatus, provider.AlibabaTair,
			row.engine(), row.EngineVersion, row.VpcId, float64(row.Capacity))
	})
}

func (row alibabaCacheRow) engine() string {
	switch engine := strings.ToLower(row.InstanceType); engine {
	case "tair":
		return "redis"
	case "memcache":
		return "memcached"
	default:
		return engine
	}
}

func (c *Client) alibabaCacheRows(ctx context.Context, region string, offset int, id string) ([]alibabaCacheRow, *int, error) {
	return c.readAlibabaCacheRows(ctx, region, offset, id, "", "")
}

func (c *Client) readAlibabaCacheRows(ctx context.Context, region string, offset int, id, tagKey, tagValue string) ([]alibabaCacheRow, *int, error) {
	number := offset/regionalInstancePageSize + 1
	query := url.Values{
		"RegionId": {region}, "PageNumber": {strconv.Itoa(number)}, "PageSize": {strconv.Itoa(regionalInstancePageSize)},
	}
	if id != "" {
		query.Set("InstanceIds", id)
	}
	if tagKey != "" {
		query.Set("Tag.1.Key", tagKey)
		query.Set("Tag.1.Value", tagValue)
	}
	var result struct {
		Code                             string
		Instances                        struct{ KVStoreInstance []alibabaCacheRow }
		PageNumber, PageSize, TotalCount *int
	}
	if err := c.alibaba(ctx, alibabaCacheEndpoint(region), "DescribeInstances", "2015-01-01", query, &result); err != nil {
		return nil, nil, err
	}
	if result.Code != "" {
		return nil, nil, c.codeFailure(result.Code)
	}
	if result.PageNumber == nil || *result.PageNumber != number || result.PageSize == nil || *result.PageSize != regionalInstancePageSize {
		return nil, nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return result.Instances.KVStoreInstance, result.TotalCount, nil
}

func alibabaCacheEndpoint(region string) string {
	if region == "cn-hangzhou" || region == "cn-hangzhou-finance" {
		return "r-kvstore.aliyuncs.com"
	}
	return "r-kvstore." + region + ".aliyuncs.com"
}
