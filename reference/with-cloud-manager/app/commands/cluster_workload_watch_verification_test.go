package commands

import (
	"bytes"
	"encoding/json"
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

func TestAcceptanceClusterWorkloadWatchVerification(t *testing.T) {
	const snapshot = "fbf79598-63ca-430f-b358-9cd2306ee1ae"
	const path = "/v1/tenants/lab/projects/compute/assets/kubernetes-clusters/cluster-a/workloads"
	build := strings.Repeat("a", 40)
	observedAt := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	since := observedAt.Add(time.Minute)
	for _, tc := range []struct {
		name     string
		issue    string
		err      string
		requests int32
	}{
		{name: "bookmark on the same snapshot", requests: 2},
		{name: "specified build without watch threshold", requests: 1},
		{name: "watch threshold without build", err: "invalid cluster workload verification manifest"},
		{name: "snapshot read missing build", err: "API build revision was not verified", requests: 1},
		{name: "status read different build", err: "API build revision was not verified", requests: 2},
		{name: "old watch round", issue: "watch_round_before_minimum", requests: 2},
		{name: "missing watch round", issue: "watch_round_unverified", requests: 2},
		{name: "retrying watch with a recent round", issue: "watch_round_unverified", requests: 2},
		{name: "snapshot replaced", err: "snapshot changed during watch verification", requests: 2},
		{name: "observation time changed", err: "snapshot changed during watch verification", requests: 2},
		{name: "record count changed", err: "snapshot changed during watch verification", requests: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := workloadVerificationManifest{
				clusterVerificationScope: clusterVerificationScope{
					Tenant: "lab", Project: "compute", Account: "cloud-account", Region: "region-a", Cluster: "cluster-a",
				},
				Version: 1, APIRevision: build, ObservedSince: observedAt, WatchRoundSince: &since,
				Expected: []workloadIdentity{{Namespace: "approved", Kind: "Deployment", Name: "private-app", UID: "app-uid"}},
			}
			info := inventory.ClusterSnapshotInfo{Snapshot: snapshot, ObservedAt: observedAt, Total: 1}
			published := since.Add(time.Second)
			status := inventory.ClusterWorkloadStatus{State: "observing", AsOf: since.Add(time.Minute),
				Snapshot: &inventory.ClusterWorkloadStatusSnapshot{
					ID: snapshot, ObservedAt: observedAt, Total: 1, WatchRoundStartedAt: &published,
				}, Watch: &inventory.ClusterWorkloadStatusPlan{Enabled: true}}
			switch tc.name {
			case "specified build without watch threshold":
				manifest.WatchRoundSince = nil
			case "watch threshold without build":
				manifest.APIRevision = ""
			case "old watch round":
				published = since.Add(-time.Second)
			case "missing watch round":
				status.Snapshot.WatchRoundStartedAt = nil
			case "retrying watch with a recent round":
				status.State = "retrying"
			case "snapshot replaced":
				status.Snapshot.ID = "69a2cdad-7ede-4270-bdd5-7095b3cc5250"
			case "observation time changed":
				status.Snapshot.ObservedAt = observedAt.Add(time.Second)
			case "record count changed":
				status.Snapshot.Total = 2
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Method != http.MethodGet || q.Get("account") != manifest.Account || q.Get("region") != manifest.Region ||
					r.Header.Get("Authorization") != "Bearer project-reader" {
					t.Error("unexpected workload verification request scope")
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set(models.BuildRevisionHeader, build)
				var response any
				switch requests.Add(1) {
				case 1:
					if r.URL.Path != path || q.Get("limit") != "100" {
						t.Error("first request did not read the workload snapshot")
					}
					if tc.name == "snapshot read missing build" {
						w.Header().Del(models.BuildRevisionHeader)
					}
					response = inventory.ClusterWorkloadsPage{ClusterSnapshotInfo: info, Workloads: []provider.ClusterWorkload{
						{Namespace: "approved", Kind: "Deployment", Name: "private-app", UID: "app-uid"},
					}}
				case 2:
					if r.URL.Path != path+"/status" || len(q) != 2 {
						t.Error("status read requested the wrong path or pagination")
					}
					if tc.name == "status read different build" {
						w.Header().Set(models.BuildRevisionHeader, strings.Repeat("b", 40))
					}
					response = status
				default:
					t.Error("unexpected extra workload verification read")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"data": response}); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			raw, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			err = RunGovernanceClient(t.Context(), []string{"verify-cluster-workloads", "lab", "compute"},
				server.URL, "project-reader", bytes.NewReader(raw), &output, nil)
			if requests.Load() != tc.requests {
				t.Fatalf("wrong number of requests: %d want %d; %v", requests.Load(), tc.requests, err)
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) || output.Len() != 0 {
					t.Fatalf("unverified workload status returned %q; %v", output.String(), err)
				}
				return
			}
			var report workloadVerificationReport
			passed := tc.issue == ""
			if parseErr := json.Unmarshal(output.Bytes(), &report); parseErr != nil || (err == nil) != passed ||
				report.ThresholdMet != passed || report.APIRevision != build || report.Snapshot != snapshot ||
				strings.Contains(output.String(), "private-app") || (!passed && !slices.Equal(report.Issues, []string{tc.issue})) {
				t.Fatalf("unexpected watch verification report: %+v; %v; %v", report, parseErr, err)
			}
			if passed && manifest.WatchRoundSince != nil &&
				(report.WatchRoundStartedAt == nil || !report.WatchRoundStartedAt.Equal(published) || report.WatchRoundSince == nil ||
					!report.WatchRoundSince.Equal(since) || !report.ObservedAt.Equal(observedAt)) {
				t.Fatalf("watch report lost the independent round timestamp: %+v", report)
			}
		})
	}
}
