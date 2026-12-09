package podmonitor

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/siteendpoint"
)

var ErrHistoryUnavailable = errors.New("pod history is unavailable")
var ErrHistoryBusy = errors.New("pod history query capacity exhausted")

type HistoryBinding struct {
	Tenant        string `json:"tenant"`
	Project       string `json:"project"`
	Cluster       string `json:"cluster"`
	Namespace     string `json:"namespace"`
	SourceCluster string `json:"source_cluster"`
}

type HistoryConfig struct {
	Endpoint string           `json:"endpoint"`
	CA       string           `json:"ca_pem"`
	Bearer   string           `json:"bearer_token,omitempty"`
	Networks []string         `json:"allowed_endpoint_cidrs"`
	Bindings []HistoryBinding `json:"bindings"`
}

type historyKey struct{ tenant, project, cluster, namespace string }
type History struct {
	client   *http.Client
	endpoint *url.URL
	bearer   string
	bindings map[historyKey]string
	limit    sync.Mutex
	tenants  map[string]int
	active   int
}

func NewHistory(config HistoryConfig) (*History, error) {
	endpoint, err := url.Parse(config.Endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Opaque != "" ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" || endpoint.RawPath != "" ||
		(endpoint.Path != "" && endpoint.Path != "/") || config.Bearer != "" && !projecthttp.ValidToken(config.Bearer) ||
		len(config.Networks) == 0 || len(config.Bindings) == 0 || len(config.Bindings) > 1000 {
		return nil, ErrInvalid
	}
	roots := x509.NewCertPool()
	if len(config.CA) > 24<<10 || !roots.AppendCertsFromPEM([]byte(config.CA)) {
		return nil, ErrInvalid
	}
	networks, err := siteendpoint.Parse(config.Networks)
	if err != nil {
		return nil, ErrInvalid
	}
	dial, err := networks.DialContext(endpoint, &net.Dialer{Timeout: 1500 * time.Millisecond, KeepAlive: 30 * time.Second})
	if err != nil {
		return nil, ErrInvalid
	}
	result := &History{endpoint: endpoint.JoinPath("api", "v1", "query_range"), bearer: config.Bearer,
		client: projecthttp.NewClient(&http.Transport{DialContext: dial, ForceAttemptHTTP2: true,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
			TLSHandshakeTimeout: 2 * time.Second, MaxResponseHeaderBytes: 32 << 10, MaxConnsPerHost: 16, MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second}),
		bindings: map[historyKey]string{}, tenants: map[string]int{}}
	assigned := map[[2]string]bool{}
	for _, binding := range config.Bindings {
		key := historyKey{binding.Tenant, binding.Project, binding.Cluster, binding.Namespace}
		source := [2]string{binding.SourceCluster, binding.Namespace}
		if !models.ValidRequestSegment(binding.Tenant) || !models.ValidRequestSegment(binding.Project) ||
			!(Key{Cluster: binding.Cluster, Namespace: binding.Namespace}).Valid() || !provider.ValidWorkloadUID(binding.SourceCluster) ||
			result.bindings[key] != "" || assigned[source] {
			return nil, ErrInvalid
		}
		result.bindings[key] = binding.SourceCluster
		assigned[source] = true
	}
	return result, nil
}

func (h *History) CloseIdleConnections() {
	if h != nil {
		h.client.CloseIdleConnections()
	}
}

func (h *History) source(scope identity.Scope, key Key) string {
	if h == nil {
		return ""
	}
	return h.bindings[historyKey{scope.Tenant, scope.Project, key.Cluster, key.Namespace}]
}

func (h *History) acquire(tenant string) bool {
	h.limit.Lock()
	defer h.limit.Unlock()
	if h.active >= 16 || h.tenants[tenant] >= 3 {
		return false
	}
	h.active++
	h.tenants[tenant]++
	return true
}

func (h *History) release(tenant string) {
	h.limit.Lock()
	defer h.limit.Unlock()
	h.active--
	h.tenants[tenant]--
	if h.tenants[tenant] == 0 {
		delete(h.tenants, tenant)
	}
}

var historyMetrics = map[string]string{
	"cpu": "cmp:pod_cpu_milli", "memory": "cmp:pod_memory_bytes",
	"receive": "cmp:pod_receive_bytes_per_second", "transmit": "cmp:pod_transmit_bytes_per_second",
	"throttle": "cmp:pod_throttled_period_ratio",
}

func (h *History) read(ctx context.Context, tenant, cluster, namespace, uid, metric string, seconds int) (Series, error) {
	step := max(15, (seconds+239)/240)
	result := Series{Source: "prometheus", Step: step, Points: []Point{}}
	name := historyMetrics[metric]
	if name == "" {
		return result, ErrInvalid
	}
	if !h.acquire(tenant) {
		return result, ErrHistoryBusy
	}
	defer h.release(tenant)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	match := "cluster=" + strconv.Quote(cluster) + ",namespace=" + strconv.Quote(namespace)
	if uid != "" {
		match += ",pod_uid=" + strconv.Quote(uid)
	}
	if metric == "receive" || metric == "transmit" {
		match += `,network_scope="pod"`
	}
	expression := "sum(" + name + "{" + match + "})"
	if metric == "throttle" {
		expression = "max(" + name + "{" + match + "})"
	}
	end := time.Now().UTC().Truncate(time.Duration(step) * time.Second)
	start := end.Add(-time.Duration(seconds) * time.Second)
	parameters := url.Values{"query": {expression}, "start": {strconv.FormatInt(start.Unix(), 10)},
		"end": {strconv.FormatInt(end.Unix(), 10)}, "step": {strconv.Itoa(step)}, "limit": {"2"}, "timeout": {"2s"}}
	target := *h.endpoint
	target.RawQuery = parameters.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return result, ErrHistoryUnavailable
	}
	if h.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+h.bearer)
	}
	req.Header.Set("Accept", "application/json")
	response, err := h.client.Do(req)
	if err != nil {
		return result, ErrHistoryUnavailable
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return result, ErrHistoryUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 128<<10+1))
	if err != nil || len(raw) > 128<<10 {
		return result, ErrHistoryUnavailable
	}
	var payload struct {
		Status string
		Data   struct {
			ResultType string
			Result     []struct{ Values [][]json.RawMessage }
		}
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Status != "success" || payload.Data.ResultType != "matrix" ||
		payload.Data.Result == nil || len(payload.Data.Result) > 1 {
		return result, ErrHistoryUnavailable
	}
	if len(payload.Data.Result) == 0 {
		return result, nil
	}
	values := payload.Data.Result[0].Values
	if len(values) > 241 {
		return result, ErrHistoryUnavailable
	}
	var previous float64
	for _, tuple := range values {
		var timestamp float64
		var exact string
		if len(tuple) != 2 || json.Unmarshal(tuple[0], &timestamp) != nil || json.Unmarshal(tuple[1], &exact) != nil ||
			timestamp < float64(start.Unix()) || timestamp > float64(end.Unix()) || timestamp <= previous {
			return Series{}, ErrHistoryUnavailable
		}
		previous = timestamp
		number, err := strconv.ParseFloat(exact, 64)
		if err != nil || math.IsInf(number, 0) || math.IsNaN(number) || number < 0 || number >= 1<<53 || metric == "throttle" && number > 1 {
			return Series{}, ErrHistoryUnavailable
		}
		result.Points = append(result.Points, Point{At: time.UnixMilli(int64(timestamp * 1000)).UTC(), Value: &number})
	}
	return result, nil
}
