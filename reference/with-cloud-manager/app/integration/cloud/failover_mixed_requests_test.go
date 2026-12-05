package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/birdordev/plumego/contract"

	"with-cloud-manager/app/commands"
)

const (
	failoverBefore uint32 = iota
	failoverTransition
	failoverUnavailable
	failoverRecovered
)

const mixedReadBudget = 250 * time.Millisecond

type mixedReadProfile struct {
	rate, seconds, workers int
	minimum                [4]int
	credential             string
	cases                  []mixedReadCase
}

type mixedReadCase struct {
	name, path string
	validate   func([]byte) error
}

func smallFailoverReadProfile(target rolloutPowerTarget) mixedReadProfile {
	return mixedReadProfile{rate: 20, seconds: 20, workers: 6, minimum: [4]int{5, 0, 5, 5},
		cases: []mixedReadCase{{name: "operation-assets", path: rolloutProject + "/assets?limit=5&kind=instance",
			validate: func(body []byte) error { return checkFailoverAssets(body, target) }}}}
}

func capacityFailoverReadProfile() mixedReadProfile {
	profile := mixedReadProfile{rate: 200, seconds: 30, workers: 32, minimum: [4]int{600, 0, 100, 600}, credential: assetCapacityToken}
	for _, sample := range []assetCapacityCase{
		{name: "first", count: 50},
		{name: "account", query: "&account=account-50", count: 50, wantAccount: "account-50"},
		{name: "rare", query: "&q=needle", count: 1, wantAccount: "account-50"},
		{name: "empty", query: "&q=no-such-asset"},
		{name: "shared", query: "&account=account-48", count: 50, wantAccount: "account-48"},
		{name: "private", query: "&account=account-49"},
	} {
		profile.cases = append(profile.cases, mixedReadCase{name: sample.name, path: mixedCapacityAssetPath + "?kind=instance&limit=50" + sample.query,
			validate: func(body []byte) error { return checkCapacityAssets(json.NewDecoder(bytes.NewReader(body)), sample) }})
	}
	return profile
}

func assertFailoverAssetCapacitySize(t *testing.T, db *sql.DB) {
	t.Helper()
	var providers, accounts, scopes, assets int
	err := db.QueryRowContext(t.Context(), `SELECT count(DISTINCT a.provider), count(DISTINCT s.account_id), count(DISTINCT s.scope_id), count(*)
		FROM cmp_inventory_scopes AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		JOIN cmp_inventory_objects AS o USING (scope_id)
		WHERE s.tenant_id='bench' AND s.kind='instance'`).Scan(&providers, &accounts, &scopes, &assets)
	if err != nil || providers != 3 || accounts != 50 || scopes != 200 || assets != 100000 {
		t.Fatalf("容量资产基线不符: 厂商=%d 账号=%d 范围=%d 资产=%d err=%v", providers, accounts, scopes, assets, err)
	}
}

func archiveFailoverReadProfile(t *testing.T, revision string, profile mixedReadProfile, phases []mixedFailoverReads) []byte {
	t.Helper()
	return marshalReclaimReleaseJSON(t, map[string]any{
		"version": 1, "api_revision": revision, "accounts": 50, "inventory_scopes": 200, "assets": 100000, "maximum_p95_ms": mixedReadBudget.Milliseconds(),
		"requests_per_second": profile.rate, "duration_seconds": profile.seconds, "requests": profile.rate * profile.seconds,
		"workers": profile.workers, "phases": phases,
	})
}

type mixedFailoverReads struct {
	Phase       string               `json:"phase"`
	Reads       int                  `json:"ok"`
	Unavailable int                  `json:"unavailable"`
	P95MS       float64              `json:"p95_ms"`
	Cases       []mixedReadCaseStats `json:"cases"`
}

type mixedReadCaseStats struct {
	Name    string  `json:"name"`
	Samples int     `json:"samples"`
	P95MS   float64 `json:"p95_ms"`
}

type mixedReadSample struct {
	phase   uint32
	status  int
	latency time.Duration
}

type mixedReadResult struct {
	phases []mixedFailoverReads
	err    error
}

type mixedReadLoad struct {
	phase     atomic.Uint32
	progress  [4]chan struct{}
	done      chan mixedReadResult
	waitLimit time.Duration
}

func TestAcceptanceFailoverReadCrossesPhaseBoundary(t *testing.T) {
	for _, crossing := range []bool{true, false} {
		t.Run(fmt.Sprintf("crossing=%t", crossing), func(t *testing.T) {
			started := make(chan struct{})
			finish := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				close(started)
				<-finish
				w.WriteHeader(http.StatusServiceUnavailable)
				if _, err := fmt.Fprintf(w, `{"error":{"code":%q,"message":"asset inventory is unavailable"}}`, contract.CodeUnavailable); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			defer close(finish)
			api := rolloutAPI{address: strings.TrimPrefix(server.URL, "http://"), client: server.Client()}
			load := startFailoverMixedReads(t, api, mixedReadProfile{rate: 1, seconds: 1, workers: 1,
				cases: []mixedReadCase{{name: "assets", path: "/assets"}}})
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("资产查询没有进入服务端")
			}
			if crossing {
				load.phase.Store(failoverTransition)
			}
			finish <- struct{}{}
			if crossing {
				phases := load.report(t)
				if phases[failoverBefore].Unavailable != 0 || phases[failoverTransition].Unavailable != 1 {
					t.Fatalf("跨阶段的 503 必须归入切换阶段: %+v", phases)
				}
				return
			}
			select {
			case result := <-load.done:
				if result.err == nil || !strings.Contains(result.err.Error(), "phase 0 returned HTTP 503") {
					t.Fatalf("健康阶段收到 503 必须失败: %v", result.err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("健康阶段的错误未返回")
			}
		})
	}
}

func startFailoverMixedReads(t *testing.T, api rolloutAPI, profile mixedReadProfile) *mixedReadLoad {
	t.Helper()
	load := &mixedReadLoad{done: make(chan mixedReadResult, 1), waitLimit: time.Duration(profile.seconds) * time.Second}
	var counts [4]atomic.Int32
	for i := range load.progress {
		load.progress[i] = make(chan struct{})
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	if profile.credential != "" {
		api.credential = profile.credential
	}
	start := time.Now()
	go func() {
		plan := commands.AssetArrivalPlan(profile.seconds, profile.rate, profile.workers, mixedReadBudget)
		samples := make([]mixedReadSample, plan.Requests)
		arrivals, err := commands.DriveAssetArrivals(ctx, start, plan, func(ctx context.Context, index int, _ time.Time) error {
			phase := load.phase.Load()
			probe := profile.cases[index%len(profile.cases)]
			status, body, err := api.request(ctx, http.MethodGet, probe.path, "", nil)
			if err != nil {
				return err
			}
			// 跨越阶段边界的请求单独计入切换阶段，稳定阶段保留原有状态门槛。
			if load.phase.Load() != phase {
				phase = failoverTransition
			}
			if status == http.StatusOK && phase != failoverUnavailable {
				err = probe.validate(body)
			} else if status == http.StatusServiceUnavailable && (phase == failoverTransition || phase == failoverUnavailable) {
				err = checkFailoverError(body, contract.CodeUnavailable, "asset inventory is unavailable")
			} else {
				err = fmt.Errorf("phase %d returned HTTP %d", phase, status)
			}
			samples[index] = mixedReadSample{phase: phase, status: status}
			if err == nil && counts[phase].Add(1) == int32(profile.minimum[phase]) {
				close(load.progress[phase])
			}
			return err
		})
		if err != nil {
			load.done <- mixedReadResult{err: err}
			return
		}
		for i, result := range arrivals {
			if result.Err != nil || result.Dropped {
				probe := profile.cases[i%len(profile.cases)]
				load.done <- mixedReadResult{err: fmt.Errorf("asset arrival %d (%s): dropped=%t, error=%v", i, probe.name, result.Dropped, result.Err)}
				return
			}
			samples[i].latency = result.Latency
		}
		phases, err := summarizeFailoverReads(profile, samples)
		load.done <- mixedReadResult{phases: phases, err: err}
	}()
	return load
}

func summarizeFailoverReads(profile mixedReadProfile, samples []mixedReadSample) ([]mixedFailoverReads, error) {
	phases := []mixedFailoverReads{{Phase: "before"}, {Phase: "transition"}, {Phase: "unavailable"}, {Phase: "recovered"}}
	var latency [4][]time.Duration
	var byCase [4][][]time.Duration
	for i := range byCase {
		byCase[i] = make([][]time.Duration, len(profile.cases))
	}
	for i, sample := range samples {
		position := i % len(profile.cases)
		latency[sample.phase] = append(latency[sample.phase], sample.latency)
		byCase[sample.phase][position] = append(byCase[sample.phase][position], sample.latency)
		if sample.status == http.StatusOK {
			phases[sample.phase].Reads++
		} else {
			phases[sample.phase].Unavailable++
		}
	}
	for i := range phases {
		phase := &phases[i]
		p95 := commands.AssetLatencyP95(latency[i])
		phase.P95MS = p95.Seconds() * 1000
		healthy := uint32(i) == failoverBefore || uint32(i) == failoverRecovered
		if len(latency[i]) < profile.minimum[i] || (healthy && p95 > mixedReadBudget) {
			return nil, fmt.Errorf("asset phase %s: samples=%d, p95=%s", phase.Phase, len(latency[i]), p95)
		}
		for j, probe := range profile.cases {
			samples := byCase[i][j]
			tail := commands.AssetLatencyP95(samples)
			if healthy && (len(samples) < profile.minimum[i]/len(profile.cases)/2 || tail > mixedReadBudget) {
				return nil, fmt.Errorf("asset phase %s case %s: samples=%d, p95=%s", phase.Phase, probe.name, len(samples), tail)
			}
			phase.Cases = append(phase.Cases, mixedReadCaseStats{Name: probe.name, Samples: len(samples), P95MS: tail.Seconds() * 1000})
		}
	}
	return phases, nil
}

func (l *mixedReadLoad) wait(t *testing.T, phase uint32) {
	t.Helper()
	select {
	case <-l.progress[phase]:
	case result := <-l.done:
		t.Fatalf("asset load ended before reaching phase %d: %v", phase, result.err)
	case <-time.After(l.waitLimit):
		t.Fatalf("asset load did not reach phase %d", phase)
	}
}

func (l *mixedReadLoad) report(t *testing.T) []mixedFailoverReads {
	t.Helper()
	select {
	case result := <-l.done:
		if result.err != nil {
			t.Fatal(result.err)
		}
		return result.phases
	case <-time.After(l.waitLimit):
		t.Fatal("asset load report did not finish")
		return nil
	}
}

func checkFailoverAssets(body []byte, target rolloutPowerTarget) error {
	var page struct {
		Data struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return err
	}
	var primary, other bool
	for _, asset := range page.Data.Items {
		primary = primary || asset.ID == target.instance
		other = other || asset.ID == target.parked
	}
	if !primary || !other || len(page.Data.Items) != 2 {
		return fmt.Errorf("asset response did not contain both expected instances: count=%d", len(page.Data.Items))
	}
	return nil
}

func assertMixedWriteRejected(t *testing.T, api rolloutAPI, key string, payload []byte, want int, code string) {
	t.Helper()
	status, body, err := api.request(t.Context(), http.MethodPost, rolloutOperations, key, payload)
	if err != nil || status != want {
		t.Fatalf("submission %s: HTTP %d, want %d: %v", key, status, want, err)
	}
	message := "account administration is unavailable"
	if want == http.StatusForbidden {
		message = "account or project access is unavailable"
	}
	if err := checkFailoverError(body, code, message); err != nil {
		t.Fatalf("submission %s: %v", key, err)
	}
}

func checkFailoverError(body []byte, code, message string) error {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return err
	}
	if envelope.Error.Code != code || envelope.Error.Message != message || len(envelope.Data) != 0 {
		return fmt.Errorf("unexpected error envelope: code=%q", envelope.Error.Code)
	}
	return nil
}
