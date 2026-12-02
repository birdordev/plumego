package publiccloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"with-cloud-manager/internal/provider"
)

type huaweiCacheKeyPoint struct {
	Timestamp int64    `json:"timestamp"`
	Value     *float64 `json:"average"`
}

type huaweiCacheKeySeries struct {
	Metric     string                       `json:"metric_name"`
	Namespace  string                       `json:"namespace"`
	Dimensions []huaweiCacheMetricDimension `json:"dimensions"`
	Points     []huaweiCacheKeyPoint        `json:"datapoints,omitempty"`
}

func (c *Client) verifyHuaweiCacheRecoveryEmpty(ctx context.Context, region string, target huaweiCacheRecoveryInstance) error {
	now := time.Now().UTC()
	createdAt, err := time.Parse(time.RFC3339Nano, target.CreatedAt)
	blocked := &provider.Failure{Kind: provider.CreationBlocked}
	if err != nil || createdAt.Before(now.Add(-24*time.Hour)) || !createdAt.Before(now) {
		return blocked
	}
	if target.Mode == "ha" {
		return c.verifyHuaweiHAKeyMetrics(ctx, region, target.ID, createdAt, now)
	}
	nodes, err := c.readHuaweiCacheClusterNodes(ctx, region, target)
	if err != nil {
		return err
	}
	metrics := make([]huaweiCacheKeySeries, 0, len(nodes))
	for _, node := range nodes {
		if node.metric != "" {
			metrics = append(metrics, huaweiCacheKeySeries{Namespace: "SYS.DCS", Metric: "keys", Dimensions: []huaweiCacheMetricDimension{
				{Name: "dcs_instance_id", Value: target.ID}, {Name: "dcs_cluster_redis_node", Value: node.metric},
			}})
		}
	}
	for batch := range slices.Chunk(metrics, 500) {
		if err := c.verifyHuaweiClusterKeyMetrics(ctx, region, target.ID, batch, createdAt, now); err != nil {
			return err
		}
	}
	current, err := c.readHuaweiCacheClusterNodes(ctx, region, target)
	if err != nil {
		return err
	}
	if !slices.Equal(nodes, current) {
		return blocked
	}
	return nil
}

func (c *Client) verifyHuaweiHAKeyMetrics(ctx context.Context, region, id string, createdAt, now time.Time) error {
	query := url.Values{"namespace": {"SYS.DCS"}, "metric_name": {"keys"}, "dim.0": {"dcs_instance_id," + id},
		"period": {"1"}, "filter": {"average"}, "from": {strconv.FormatInt(now.Add(-3*time.Minute).UnixMilli(), 10)},
		"to": {strconv.FormatInt(now.UnixMilli(), 10)}}
	endpoint := c.huaweiCacheMetricEndpoint(region, "metric-data")
	endpoint.RawQuery = query.Encode()
	var result huaweiCacheKeySeries
	if err := c.readHuawei(ctx, endpoint, &result); err != nil {
		return err
	}
	return validateHuaweiCacheKeyPoints(result, createdAt, now)
}

func (c *Client) verifyHuaweiClusterKeyMetrics(ctx context.Context, region, id string, metrics []huaweiCacheKeySeries, createdAt, now time.Time) error {
	body, err := json.Marshal(struct {
		Metrics []huaweiCacheKeySeries `json:"metrics"`
		From    int64                  `json:"from"`
		To      int64                  `json:"to"`
		Period  string                 `json:"period"`
		Filter  string                 `json:"filter"`
	}{metrics, now.Add(-3 * time.Minute).UnixMilli(), now.UnixMilli(), "1", "average"})
	if err != nil {
		return err
	}
	endpoint := c.huaweiCacheMetricEndpoint(region, "batch-query-metric-data")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Auth-Token", c.profile.IAMToken)
	var result struct{ Metrics []huaweiCacheKeySeries }
	if err := c.request(req, &result); err != nil {
		return err
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if len(result.Metrics) != len(metrics) {
		return invalid
	}
	expected := make(map[string]struct{}, len(metrics))
	for _, metric := range metrics {
		expected[metric.Dimensions[1].Value] = struct{}{}
	}
	for _, metric := range result.Metrics {
		node := huaweiCacheNodeMetric(id, metric.Dimensions)
		if _, ok := expected[node]; !ok || metric.Namespace != "SYS.DCS" {
			return invalid
		}
		delete(expected, node)
		if err := validateHuaweiCacheKeyPoints(metric, createdAt, now); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) huaweiCacheMetricEndpoint(region, operation string) url.URL {
	return url.URL{Scheme: "https", Host: "ces." + region + ".myhuaweicloud.com", Path: "/V1.0/" + c.profile.ProjectID + "/" + operation}
}

func validateHuaweiCacheKeyPoints(series huaweiCacheKeySeries, createdAt, now time.Time) error {
	if series.Metric != "keys" || len(series.Points) > 4 {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	blocked := &provider.Failure{Kind: provider.CreationBlocked}
	oldest, newest := now.UnixMilli(), int64(0)
	window := now.Add(-3 * time.Minute).UnixMilli()
	for _, point := range series.Points {
		if point.Value == nil || *point.Value != 0 || point.Timestamp < window || point.Timestamp <= createdAt.UnixMilli() ||
			point.Timestamp > now.UnixMilli() {
			return blocked
		}
		oldest, newest = min(oldest, point.Timestamp), max(newest, point.Timestamp)
	}
	if newest-oldest < (45*time.Second).Milliseconds() || newest < now.Add(-2*time.Minute).UnixMilli() {
		return blocked
	}
	return nil
}
