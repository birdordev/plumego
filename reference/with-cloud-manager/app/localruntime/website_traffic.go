package localruntime

import (
	"encoding/hex"
	"time"
)

const (
	WebsiteTrafficMigration = "0393_local_website_traffic"
	maxTrafficSites         = 16
	maxTrafficRecords       = 256
	maxTrafficRecordBytes   = 1 << 40
	trafficRetention        = 7 * 24 * time.Hour
)

var latencyLimits = [...]int64{25, 100, 250, 500, 1000, 2500, 10_000, 30_000}

type WebsiteTrafficCursor struct {
	File   string `json:"file,omitempty"`
	Offset int64  `json:"offset"`
	Anchor string `json:"anchor,omitempty"`
	Skip   bool   `json:"skip,omitempty"`
}

type WebsiteTrafficCheckpoint struct {
	Revision int64                `json:"revision"`
	Format   string               `json:"format,omitempty"`
	Cursor   WebsiteTrafficCursor `json:"cursor"`
}

type WebsiteTrafficCounts struct {
	Requests      int64 `json:"requests"`
	BytesIn       int64 `json:"bytes_in"`
	BytesOut      int64 `json:"bytes_out"`
	PageViews     int64 `json:"page_views"`
	Redirects     int64 `json:"redirects"`
	ClientErrors  int64 `json:"client_errors"`
	GatewayBlocks int64 `json:"gateway_blocks,omitempty"`
	ServerErrors  int64 `json:"server_errors"`
	SlowRequests  int64 `json:"slow_requests"`
}

type WebsiteTrafficBucket struct {
	At    time.Time `json:"at"`
	Route string    `json:"route"`
	WebsiteTrafficCounts
	Latency [len(latencyLimits) + 1]int64 `json:"latency"`
}

type WebsiteTrafficBatch struct {
	After      int64                     `json:"after"`
	Format     string                    `json:"format"`
	Cursor     WebsiteTrafficCursor      `json:"cursor"`
	Gap        bool                      `json:"gap,omitempty"`
	Dropped    int64                     `json:"dropped,omitempty"`
	Buckets    []WebsiteTrafficBucket    `json:"buckets"`
	RuleBlocks []WebsiteGatewayRuleBlock `json:"rule_blocks,omitempty"`
}

func validTrafficFormat(format string) bool { return format == "nginx" || format == "caddy" }

func trafficDigest(value string) bool {
	data, err := hex.DecodeString(value)
	return len(value) == 64 && err == nil && hex.EncodeToString(data) == value
}

func validTrafficCursor(c WebsiteTrafficCursor) bool {
	return trafficDigest(c.File) && c.Offset >= 0 && c.Offset < 1<<60 &&
		(c.Offset == 0 && c.Anchor == "" && !c.Skip || c.Offset > 0 && trafficDigest(c.Anchor))
}

func (b WebsiteTrafficBatch) valid(now time.Time) bool {
	if b.After < 0 || !validTrafficFormat(b.Format) || !validTrafficCursor(b.Cursor) ||
		b.Buckets == nil || len(b.Buckets) > maxTrafficRecords || b.Dropped < 0 || b.Dropped > maxTrafficRecords {
		return false
	}
	type key struct {
		at    int64
		route string
	}
	seen := make(map[key]bool, len(b.Buckets))
	var ruleCapacity map[int64]int64
	if len(b.RuleBlocks) != 0 {
		ruleCapacity = make(map[int64]int64)
	}
	count := b.Dropped
	for _, item := range b.Buckets {
		dim := key{item.At.Unix(), item.Route}
		if seen[dim] || !validLabel.MatchString(item.Route) || !item.At.Equal(item.At.Truncate(time.Minute)) ||
			item.At.Before(now.Add(-trafficRetention-5*time.Minute)) || item.At.After(now.Add(2*time.Minute)) ||
			!item.validCounts() || (b.Format != "caddy" && item.GatewayBlocks != 0) {
			return false
		}
		seen[dim] = true
		count += item.Requests
		if ruleCapacity != nil {
			ruleCapacity[dim.at] += item.GatewayBlocks
		}
	}
	return count <= maxTrafficRecords && (count == 0 || b.Cursor.Offset > 0) && b.validGatewayRules(ruleCapacity)
}

func (b WebsiteTrafficBucket) validCounts() bool {
	if b.Requests <= 0 || b.Requests > maxTrafficRecords || b.BytesIn < 0 || b.BytesOut < 0 ||
		b.BytesIn > b.Requests*maxTrafficRecordBytes || b.BytesOut > b.Requests*maxTrafficRecordBytes {
		return false
	}
	for _, count := range []int64{b.PageViews, b.Redirects, b.ClientErrors, b.ServerErrors, b.SlowRequests} {
		if count < 0 || count > b.Requests {
			return false
		}
	}
	if b.GatewayBlocks < 0 || b.GatewayBlocks > b.ClientErrors || b.Redirects+b.ClientErrors+b.ServerErrors+b.PageViews > b.Requests {
		return false
	}
	var requests int64
	for _, count := range b.Latency {
		if count < 0 || count > b.Requests {
			return false
		}
		requests += count
	}
	return requests == b.Requests
}
