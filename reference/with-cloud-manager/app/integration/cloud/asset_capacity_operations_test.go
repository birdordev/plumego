package cloudtest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/operations"
)

func TestAssetCapacityOperationsUsesScheduledWindow(t *testing.T) {
	for _, mode := range []string{"pass", "settlement retry", "below minimum", "other window", "unsettled", "stale clock"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			cohort := latencyGateFixtureCase("cold-tenant", "tencent-cvm")
			start := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
			until := start.Add(time.Second)
			settledAfter := until.Add(time.Second)
			var assetReads, operationReads atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+assetCapacityToken {
					t.Error("unexpected capacity request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/tenants/bench/projects/ops/assets":
					if assetReads.Add(1) > 2 && time.Now().Before(start) {
						t.Error("load began before the approved start")
					}
					if r.URL.Query().Get("q") == "absent" {
						_, _ = io.WriteString(w, capacityEmpty)
					} else {
						_, _ = io.WriteString(w, capacityOwned)
					}
				case "/v1/tenants/bench/projects/ops/operation-latency":
					attempt := operationReads.Add(1)
					q := r.URL.Query()
					if q.Get("from") != start.Format(time.RFC3339Nano) || q.Get("until") != until.Format(time.RFC3339Nano) ||
						q.Get("account") != cohort.Account || q.Get("region") != cohort.Region || q.Get("action") != cohort.Action ||
						time.Now().Before(settledAfter) || assetReads.Load() != 22 {
						t.Error("operations were sampled outside the approved workload scope or before settlement")
					}
					snapshot := latencyGateFixtureReport(commands.OperationLatencyGateManifest{Tenant: "bench", Project: "ops", From: start, Until: until}, cohort)
					snapshot.AsOf = settledAfter
					switch mode {
					case "settlement retry":
						if attempt == 1 {
							snapshot.AsOf = settledAfter.Add(-100 * time.Millisecond)
						}
					case "below minimum":
						snapshot.Summary = operations.LatencyTotals{}
						snapshot.Providers = []operations.ProviderLatency{}
					case "other window":
						snapshot.From = snapshot.From.Add(time.Microsecond)
					case "unsettled":
						snapshot.AsOf = until
					case "stale clock":
						snapshot.AsOf = start.Add(-time.Second)
					}
					if err := json.NewEncoder(w).Encode(map[string]any{"data": snapshot}); err != nil {
						t.Error(err)
					}
				default:
					t.Error("unexpected capacity request path")
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			t.Cleanup(server.Close)
			manifest := capacityOperationsFixtureManifest(t, assetCapacityWorkload, start, 1, []commands.OperationLatencyGateCase{cohort})
			report, output, err := runAssetCapacityFixture(t.Context(), server, manifest)
			wantPassed := mode == "pass" || mode == "settlement retry"
			wantReads := int32(1)
			if mode == "settlement retry" || mode == "unsettled" {
				wantReads = 2
			}
			if (err == nil) != wantPassed || report.ThresholdMet != wantPassed || report.StartedAt == nil ||
				!report.StartedAt.Equal(start) || report.FinishedAt.Before(settledAfter) || operationReads.Load() != wantReads ||
				!strings.Contains(output, `"operations":`) || strings.Contains(output, assetCapacityToken) {
				t.Fatalf("operation capacity evidence did not cover the workload: %s %v", output, err)
			}
			issues := map[string]string{"below minimum": "accepted_below_minimum", "other window": "snapshot_invalid",
				"unsettled": "settlement_open", "stale clock": "window_open"}
			if expected := issues[mode]; expected != "" && !strings.Contains(output, expected) {
				t.Fatalf("missing operation capacity finding %q: %s", expected, output)
			}
		})
	}
}

func TestAssetCapacityOperationsRejectsExpiredAndCanceledWindows(t *testing.T) {
	cohort := latencyGateFixtureCase("cold-tenant", "tencent-cvm")
	var reads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("q") == "absent" {
			_, _ = io.WriteString(w, capacityEmpty)
		} else {
			_, _ = io.WriteString(w, capacityOwned)
		}
	}))
	t.Cleanup(server.Close)
	past := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	expired := capacityOperationsFixtureManifest(t, assetCapacityWorkload, past, 0, []commands.OperationLatencyGateCase{cohort})
	if _, output, err := runAssetCapacityFixture(t.Context(), server, expired); err == nil || output != "" || reads.Load() != 0 {
		t.Fatalf("expired schedule started the preflight: %s %v", output, err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	future := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	canceled := capacityOperationsFixtureManifest(t, assetCapacityWorkload, future, 0, []commands.OperationLatencyGateCase{cohort})
	_, output, err := runAssetCapacityFixture(ctx, server, canceled)
	if !errors.Is(err, context.DeadlineExceeded) || output != "" || reads.Load() > 2 {
		t.Fatalf("canceled schedule started load or published evidence: %s %v", output, err)
	}
}

func TestAssetCapacityOperationsRejectsInvalidCohorts(t *testing.T) {
	start := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	cohort := latencyGateFixtureCase("compute", "alibaba-ecs")
	duplicate := cohort
	duplicate.Name = "same-scope"
	for _, manifest := range []string{
		capacityOperationsFixtureManifest(t, assetCapacityWorkload, start, -1, []commands.OperationLatencyGateCase{cohort}),
		capacityOperationsFixtureManifest(t, assetCapacityWorkload, start.Add(time.Nanosecond), 0, []commands.OperationLatencyGateCase{cohort}),
		capacityOperationsFixtureManifest(t, assetCapacityWorkload, start, 0, []commands.OperationLatencyGateCase{cohort, duplicate}),
	} {
		if _, _, err := commands.ReadAssetCapacityManifest(strings.NewReader(manifest), "bench", "ops"); err == nil {
			t.Fatal("unsupported settlement, imprecise start, or duplicate operation scope was accepted")
		}
	}
}

func TestAssetCapacityOperationsDoesNotStartAfterSlowPreflight(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			timer := time.NewTimer(600 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-r.Context().Done():
				return
			case <-timer.C:
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("q") == "absent" {
			_, _ = io.WriteString(w, capacityEmpty)
		} else {
			_, _ = io.WriteString(w, capacityOwned)
		}
	}))
	t.Cleanup(server.Close)
	start := time.Now().UTC().Add(400 * time.Millisecond).Truncate(time.Microsecond)
	cohort := latencyGateFixtureCase("quiet-tenant", "huawei-ecs")
	manifest := capacityOperationsFixtureManifest(t, assetCapacityWorkload, start, 0, []commands.OperationLatencyGateCase{cohort})
	report, output, err := runAssetCapacityFixture(t.Context(), server, manifest)
	if err == nil || report.ThresholdMet || report.StartedAt != nil || report.Operations == nil ||
		report.Operations.Issue != "start_missed" || calls.Load() != 2 {
		t.Fatalf("late preflight silently shifted the approved test window: %s %v", output, err)
	}
}

func capacityOperationsFixtureManifest(t *testing.T, base string, start time.Time, settleSeconds int, cases []commands.OperationLatencyGateCase) string {
	t.Helper()
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal([]byte(base), &manifest); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"start_at": start, "settle_seconds": settleSeconds, "cases": cases})
	if err != nil {
		t.Fatal(err)
	}
	manifest["operations"] = data
	combined, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return string(combined)
}
