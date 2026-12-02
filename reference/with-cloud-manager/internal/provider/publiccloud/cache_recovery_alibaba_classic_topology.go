package publiccloud

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"with-cloud-manager/internal/provider"
)

type alibabaClassicCacheShard struct {
	index    int
	name     string
	capacity int64
}

func (c *Client) readAlibabaClassicCacheTopology(ctx context.Context, region, instance string) ([]alibabaClassicCacheShard, error) {
	params := url.Values{"InstanceId": {instance}}
	var result struct {
		InstanceId, Code string
		RedisShardList   struct {
			NodeInfo []struct{ NodeId, NodeType, SubInstanceType, Capacity string }
		}
	}
	if err := c.alibaba(ctx, alibabaCacheEndpoint(region), "DescribeLogicInstanceTopology", "2015-01-01", params, &result); err != nil {
		return nil, err
	}
	if result.Code != "" {
		return nil, c.codeFailure(result.Code)
	}
	rows := result.RedisShardList.NodeInfo
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if result.InstanceId != instance || len(rows) < 2 || len(rows) > 4*provider.MaxAlibabaCacheBackupJobs {
		return nil, invalid
	}
	shards := make([]alibabaClassicCacheShard, 0, len(rows))
	seen := make(map[int]struct{})
	for _, row := range rows {
		if row.NodeType != "db" {
			return nil, invalid
		}
		if row.SubInstanceType == "readonly" {
			continue
		}
		if row.SubInstanceType != "master" {
			return nil, invalid
		}
		name, physical, hasPhysical := strings.Cut(row.NodeId, "#")
		rawIndex, own := strings.CutPrefix(name, instance+"-db-")
		index, indexErr := strconv.Atoi(rawIndex)
		capacity, sizeErr := strconv.ParseInt(row.Capacity, 10, 64)
		if !own || indexErr != nil || index < 0 || strconv.Itoa(index) != rawIndex || sizeErr != nil || capacity <= 0 ||
			(hasPhysical && !provider.ValidAlibabaCacheBackupNumber(physical)) {
			return nil, invalid
		}
		if _, duplicate := seen[index]; duplicate {
			return nil, invalid
		}
		seen[index] = struct{}{}
		shards = append(shards, alibabaClassicCacheShard{index, name, capacity})
	}
	if len(shards) < 2 || len(shards) > provider.MaxAlibabaCacheBackupJobs {
		return nil, invalid
	}
	slices.SortFunc(shards, func(a, b alibabaClassicCacheShard) int {
		return cmp.Compare(a.index, b.index)
	})
	return shards, nil
}

func (c *Client) verifyAlibabaClassicCacheCloneTopology(ctx context.Context, region, sourceID, targetID string, count int) error {
	source, err := c.readAlibabaClassicCacheTopology(ctx, region, sourceID)
	if err != nil {
		return err
	}
	target, err := c.readAlibabaClassicCacheTopology(ctx, region, targetID)
	if err != nil {
		return err
	}
	if len(source) != count || len(target) != count {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	for i, shard := range target {
		if shard.capacity != source[i].capacity {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
	}
	return nil
}
