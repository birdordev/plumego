package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceProjectClusterNodePoolVerification(t *testing.T) {
	const snapshot = "fbf79598-63ca-430f-b358-9cd2306ee1ae"
	since := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	revision := strings.Repeat("a", 40)
	zero, off := 0, false
	pools := make([]provider.ClusterNodePool, 101)
	for i := range pools {
		pools[i] = provider.ClusterNodePool{ID: fmt.Sprintf("np-%03d", i), Name: fmt.Sprintf("private-pool-%03d", i),
			CurrentNodes: &zero, Autoscaling: &off}
	}
	for _, tc := range []struct {
		name     string
		issue    string
		err      string
		requests int32
	}{
		{name: "complete snapshot", requests: 2},
		{name: "explicit empty snapshot", requests: 1},
		{name: "unknown is not false", issue: "node_pool_projection_mismatch", requests: 2},
		{name: "unknown is not zero", issue: "node_pool_projection_mismatch", requests: 2},
		{name: "snapshot too old", issue: "snapshot_before_minimum", requests: 2},
		{name: "duplicates across pages", err: "invalid or duplicate node pools", requests: 2},
		{name: "new revision on second page", err: "API build revision was not verified", requests: 2},
		{name: "missing revision", err: "API build revision was not verified", requests: 1},
		{name: "duplicate revision header", err: "API build revision was not verified", requests: 1},
		{name: "empty manifest is required", err: "invalid cluster node pool verification manifest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expected, observed := slices.Clone(pools), slices.Clone(pools)
			slices.Reverse(expected)
			at := since.Add(time.Second)
			switch tc.name {
			case "explicit empty snapshot":
				expected, observed = []provider.ClusterNodePool{}, []provider.ClusterNodePool{}
			case "unknown is not false":
				observed[100].Autoscaling = nil
			case "unknown is not zero":
				observed[100].CurrentNodes = nil
			case "snapshot too old":
				at = since.Add(-time.Second)
			case "duplicates across pages":
				observed[100] = observed[0]
			case "empty manifest is required":
				expected = nil
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet ||
					r.URL.Path != "/v1/tenants/lab/projects/compute/assets/kubernetes-clusters/cluster-a/node-pools" ||
					r.Header.Get("Authorization") != "Bearer project-read-token" {
					t.Error("unexpected method, path, or authorization")
				}
				q := r.URL.Query()
				if q.Get("account") != "fixture-cloud" || q.Get("region") != "fixture-region" || q.Get("limit") != "100" {
					t.Error("unexpected snapshot scope or page limit")
				}
				if tc.name != "missing revision" {
					w.Header().Set(models.BuildRevisionHeader, revision)
				}
				if tc.name == "duplicate revision header" {
					w.Header().Add(models.BuildRevisionHeader, revision)
				}
				page := inventory.ClusterNodePoolsPage{
					ClusterSnapshotInfo: inventory.ClusterSnapshotInfo{Snapshot: snapshot, ObservedAt: at, Total: len(observed)},
				}
				switch requests.Add(1) {
				case 1:
					if q.Has("snapshot") || q.Has("offset") {
						t.Error("unexpected first page parameters")
					}
					page.Pools = observed[:min(100, len(observed))]
					if len(observed) > 100 {
						page.NextOffset = 100
					}
				case 2:
					if q.Get("snapshot") != snapshot || q.Get("offset") != "100" {
						t.Error("second page not bound to the first snapshot")
					}
					if tc.name == "new revision on second page" {
						w.Header().Set(models.BuildRevisionHeader, strings.Repeat("b", 40))
					}
					page.Pools = observed[100:]
				default:
					t.Error("unexpected extra page")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{"data": page}); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)

			manifest := nodePoolVerificationManifest{
				clusterVerificationScope: clusterVerificationScope{
					Tenant: "lab", Project: "compute", Account: "fixture-cloud", Region: "fixture-region", Cluster: "cluster-a",
				},
				Version: 1, APIRevision: revision, ObservedSince: since, Expected: expected,
			}
			raw, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			err = RunGovernanceClient(t.Context(), []string{"verify-cluster-node-pools", "lab", "compute"},
				server.URL, "project-read-token", bytes.NewReader(raw), &output, nil)
			if requests.Load() != tc.requests {
				t.Fatalf("GET requests=%d, want %d; err=%v", requests.Load(), tc.requests, err)
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) || output.Len() != 0 {
					t.Fatalf("unverified snapshot produced output=%q, err=%v", output.String(), err)
				}
				return
			}
			var report nodePoolVerificationReport
			passed := tc.issue == ""
			if parseErr := json.Unmarshal(output.Bytes(), &report); parseErr != nil || (err == nil) != passed ||
				report.ThresholdMet != passed || report.Snapshot != snapshot || report.APIRevision != revision ||
				report.ManifestSHA256 != releaseSHA256(raw) || report.ObservedPools != len(observed) ||
				strings.Contains(output.String(), "private-pool-") ||
				(!passed && !slices.Equal(report.Issues, []string{tc.issue})) {
				t.Fatalf("unexpected verification report: %+v; %v; %v", report, parseErr, err)
			}
		})
	}
}
