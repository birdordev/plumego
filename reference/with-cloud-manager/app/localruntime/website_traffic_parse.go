package localruntime

import (
	"encoding/json"
	"math"
	"mime"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

type websiteTrafficRecord struct {
	at           time.Time
	status       int
	elapsedMS    int64
	in           int64
	out          int64
	method       string
	uri          string
	content      string
	gatewayBlock bool
	gatewayRule  string
}

func parseWebsiteTrafficLine(raw []byte, format string) (websiteTrafficRecord, bool) {
	if format == "caddy" {
		return parseCaddyTraffic(raw)
	}
	var input struct {
		At      string `json:"at"`
		Status  string `json:"status"`
		Latency string `json:"duration"`
		In      string `json:"in"`
		Out     string `json:"out"`
		Method  string `json:"method"`
		URI     string `json:"uri"`
		Content string `json:"content_type"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return websiteTrafficRecord{}, false
	}
	at, atErr := strconv.ParseFloat(input.At, 64)
	duration, durErr := strconv.ParseFloat(input.Latency, 64)
	status, statusErr := strconv.Atoi(input.Status)
	in, inErr := strconv.ParseInt(input.In, 10, 64)
	out, outErr := strconv.ParseInt(input.Out, 10, 64)
	if atErr != nil || durErr != nil || statusErr != nil || inErr != nil || outErr != nil {
		return websiteTrafficRecord{}, false
	}
	return newWebsiteTrafficRecord(at, duration, status, in, out, input.Method, input.URI, input.Content)
}

func parseCaddyTraffic(raw []byte) (websiteTrafficRecord, bool) {
	var event struct {
		At             float64 `json:"ts"`
		Status         int     `json:"status"`
		Latency        float64 `json:"duration"`
		In             int64   `json:"bytes_read"`
		Out            int64   `json:"size"`
		Message        string  `json:"msg"`
		AccessDecision string  `json:"plumego_access_decision"`
		AccessRule     string  `json:"plumego_access_rule"`
		Request        struct {
			URI    string `json:"uri"`
			Method string `json:"method"`
		} `json:"request"`
		Headers struct {
			ContentType []string `json:"Content-Type"`
		} `json:"resp_headers"`
	}
	if json.Unmarshal(raw, &event) != nil || event.Message != "handled request" {
		return websiteTrafficRecord{}, false
	}
	var content string
	if len(event.Headers.ContentType) > 0 {
		content = event.Headers.ContentType[0]
	}
	record, ok := newWebsiteTrafficRecord(event.At, event.Latency, event.Status, event.In, event.Out, event.Request.Method, event.Request.URI, content)
	if ok && event.Status == 403 && event.AccessDecision == delivery.GatewayBlockLogValue {
		record.gatewayBlock = true
		if websiteGatewayRule.MatchString(event.AccessRule) {
			record.gatewayRule = event.AccessRule
		}
	}
	return record, ok
}

func newWebsiteTrafficRecord(at, duration float64, status int, in, out int64, method, uri, content string) (websiteTrafficRecord, bool) {
	if math.IsNaN(at) || at < 946684800 || at > 7258118400 || math.IsNaN(duration) ||
		duration < 0 || duration > 86400 || status < 100 || status > 599 || in < 0 || out < 0 ||
		in > maxTrafficRecordBytes || out > maxTrafficRecordBytes || method == "" || uri == "" {
		return websiteTrafficRecord{}, false
	}
	uri, _, _ = strings.Cut(uri, "?")
	return websiteTrafficRecord{at: time.UnixMilli(int64(math.Round(at * 1000))).UTC(),
		status: status, elapsedMS: int64(math.Round(duration * 1000)), in: in, out: out,
		method: method, uri: uri, content: content}, true
}

func trafficRoute(uri string, routes map[string]string) string {
	var matched string
	label := "other"
	for prefix, candidate := range routes {
		if len(prefix) > len(matched) && (uri == prefix || strings.HasPrefix(uri, strings.TrimSuffix(prefix, "/")+"/")) {
			matched, label = prefix, candidate
		}
	}
	return label
}

func (b *WebsiteTrafficBucket) appendRecord(record websiteTrafficRecord) {
	b.Requests++
	b.BytesIn += record.in
	b.BytesOut += record.out
	switch record.status / 100 {
	case 2:
		mimeType, _, err := mime.ParseMediaType(record.content)
		if err == nil && record.method == "GET" && mimeType == "text/html" {
			b.PageViews++
		}
	case 3:
		b.Redirects++
	case 4:
		b.ClientErrors++
		if record.gatewayBlock {
			b.GatewayBlocks++
		}
	case 5:
		b.ServerErrors++
	}
	if record.elapsedMS >= 1000 {
		b.SlowRequests++
	}
	for index, upper := range latencyLimits {
		if record.elapsedMS <= upper {
			b.Latency[index]++
			return
		}
	}
	b.Latency[len(latencyLimits)]++
}
