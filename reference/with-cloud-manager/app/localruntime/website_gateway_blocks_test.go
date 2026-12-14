package localruntime

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestWebsiteGatewayBlocksOnlyCountMarkedForbiddenRequests(t *testing.T) {
	var bucket WebsiteTrafficBucket
	for _, input := range []struct {
		status int
		marker string
	}{
		{403, "blocked"}, {403, ""}, {403, "unknown"}, {200, "blocked"},
	} {
		raw := fmt.Appendf(nil, `{"ts":1789305300,"status":%d,"duration":0.001,"msg":"handled request",
			"plumego_access_decision":%q,"request":{"uri":"/test","method":"GET","headers":{"Plumego-Access-Decision":["blocked"]}}}`, input.status, input.marker)
		record, ok := parseWebsiteTrafficLine(raw, "caddy")
		if !ok {
			t.Fatal("valid access log was rejected")
		}
		bucket.appendRecord(record)
	}
	if bucket.Requests != 4 || bucket.ClientErrors != 3 || bucket.GatewayBlocks != 1 {
		t.Fatalf("incorrect counts: %+v", bucket)
	}
	now := time.Now().UTC().Truncate(time.Minute)
	bucket.At = now
	bucket.Route = "other"
	batch := WebsiteTrafficBatch{Format: "caddy", Cursor: WebsiteTrafficCursor{Offset: 1,
		File: strings.Repeat("a", 64), Anchor: strings.Repeat("b", 64)}, Buckets: []WebsiteTrafficBucket{bucket}}
	if !batch.valid(now) {
		t.Fatal("valid Caddy bucket was rejected")
	}
	batch.Buckets[0].GatewayBlocks = 4
	if batch.valid(now) {
		t.Fatal("gateway blocks exceeded total client errors")
	}
	batch.Buckets[0].GatewayBlocks = 1
	batch.Format = "nginx"
	if batch.valid(now) {
		t.Fatal("accepted Caddy counters from an Nginx source")
	}
}

func TestWebsiteGatewayRuleAttributionRequiresGatewayBlockMarker(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	var logs []string
	for _, event := range []struct {
		status int
		marker string
		rule   string
	}{
		{403, "blocked", "site/preview"},
		{403, "blocked", "site/preview"},
		{403, "blocked", "gateway/preview"},
		{403, "blocked", "bad/id"},
		{403, "", "site/preview"},
		{200, "blocked", "site/preview"},
	} {
		logs = append(logs, fmt.Sprintf(`{"ts":%d,"status":%d,"duration":0.001,"msg":"handled request",`+
			`"plumego_access_decision":%q,"plumego_access_rule":%q,"request":{"uri":"/forms","method":"GET"}}`,
			now.Unix(), event.status, event.marker, event.rule))
	}
	batch := WebsiteTrafficBatch{Format: "caddy", Cursor: WebsiteTrafficCursor{Offset: 1,
		File: strings.Repeat("a", 64), Anchor: strings.Repeat("b", 64)}}
	// Access logs store one record per line.
	data := strings.Join(logs, "\n") + "\n"
	consumed, skip := aggregateTrafficLines([]byte(data), false, false, websiteTrafficSource{Format: "caddy"}, now, &batch)
	if consumed != len(data) || skip || len(batch.Buckets) != 1 || batch.Buckets[0].GatewayBlocks != 4 ||
		len(batch.RuleBlocks) != 2 || batch.RuleBlocks[0].Rule != "site/preview" || batch.RuleBlocks[0].Blocks != 2 ||
		batch.RuleBlocks[1].Rule != "gateway/preview" || batch.RuleBlocks[1].Blocks != 1 || !batch.valid(now) {
		t.Fatalf("incorrect named block counts: %+v", batch)
	}
	batch.RuleBlocks[1].Blocks = 3
	if batch.valid(now) {
		t.Fatal("named counts may not exceed the gateway total in the same minute")
	}
}
