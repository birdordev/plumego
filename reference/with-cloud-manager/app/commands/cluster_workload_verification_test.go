package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceProjectClusterWorkloadVerification(t *testing.T) {
	const firstSnapshot = "fbf79598-63ca-430f-b358-9cd2306ee1ae"
	const otherSnapshot = "69a2cdad-7ede-4270-bdd5-7095b3cc5250"
	since := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	expected := make([]provider.ClusterWorkload, 101)
	for i := range expected {
		expected[i] = provider.ClusterWorkload{Namespace: "approved", Kind: "Deployment",
			Name: fmt.Sprintf("work-%03d", i), UID: fmt.Sprintf("fixture-uid-%03d", i)}
	}
	for _, tc := range []struct {
		name       string
		issue      string
		httpStatus int
		uncertain  bool
		invalid    bool
		requests   int32
	}{
		{name: "complete snapshot", requests: 2},
		{name: "different UID at the same name", issue: "workload_set_mismatch", requests: 2},
		{name: "unexpected namespace", issue: "workload_set_mismatch", requests: 2},
		{name: "old snapshot", issue: "snapshot_before_minimum", requests: 2},
		{name: "different snapshot identity", uncertain: true, requests: 2},
		{name: "wrong next offset", uncertain: true, requests: 1},
		{name: "snapshot conflict", httpStatus: http.StatusConflict, requests: 2},
		{name: "hidden cluster", httpStatus: http.StatusNotFound, requests: 1},
		{name: "duplicate manifests fields", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observed := append([]provider.ClusterWorkload(nil), expected...)
			observedAt := since.Add(time.Second)
			switch tc.name {
			case "different UID at the same name":
				observed[100].UID = "replacement-uid"
			case "unexpected namespace":
				observed[100].Namespace = "unapproved"
			case "old snapshot":
				observedAt = since.Add(-time.Second)
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodGet || request.URL.Path != "/v1/tenants/lab/projects/compute/assets/kubernetes-clusters/cls-fixture/workloads" ||
					request.Header.Get("Authorization") != "Bearer project-read-token" {
					t.Errorf("unexpected request method, path or authorization")
				}
				query := request.URL.Query()
				if query.Get("account") != "cloud-fixture" || query.Get("region") != "fixture-region" ||
					query.Get("limit") != "100" {
					t.Errorf("scope lost from page query")
				}
				page := inventory.ClusterWorkloadsPage{
					ClusterSnapshotInfo: inventory.ClusterSnapshotInfo{Snapshot: firstSnapshot, ObservedAt: observedAt, Total: 101},
				}
				switch requests.Add(1) {
				case 1:
					if query.Has("snapshot") || (query.Get("offset") != "" && query.Get("offset") != "0") {
						t.Error("first page was unexpectedly pinned")
					}
					if tc.httpStatus == http.StatusNotFound {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					page.Workloads, page.NextOffset = observed[:100], 100
					if tc.name == "wrong next offset" {
						page.NextOffset--
					}
				case 2:
					if query.Get("offset") != strconv.Itoa(100) || query.Get("snapshot") != firstSnapshot {
						t.Error("second page was not pinned to the first snapshot")
					}
					if tc.httpStatus == http.StatusConflict {
						w.WriteHeader(http.StatusConflict)
						return
					}
					page.Workloads = observed[100:]
					if tc.name == "different snapshot identity" {
						page.Snapshot = otherSnapshot
					}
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
			defer server.Close()
			raw, err := json.Marshal(map[string]any{"version": 1, "tenant": "lab", "project": "compute", "account": "cloud-fixture",
				"region": "fixture-region", "cluster": "cls-fixture", "observed_since": since, "expected_workloads": expected})
			if err != nil {
				t.Fatal(err)
			}
			if tc.invalid {
				raw = append([]byte(`{"project":"different",`), raw[1:]...)
			}
			var output bytes.Buffer
			err = RunGovernanceClient(t.Context(), []string{"verify-cluster-workloads", "lab", "compute"},
				server.URL, "project-read-token", bytes.NewReader(raw), &output, nil)
			if requests.Load() != tc.requests {
				t.Fatalf("GET requests=%d, want %d; err=%v", requests.Load(), tc.requests, err)
			}
			if tc.httpStatus != 0 || tc.uncertain || tc.invalid {
				var status *projecthttp.StatusError
				if err == nil || output.Len() != 0 || (tc.httpStatus != 0 && (!errors.As(err, &status) || status.Status != tc.httpStatus)) {
					t.Fatalf("incomplete verification returned output=%q, err=%v", output.String(), err)
				}
				return
			}
			var report struct {
				Snapshot       string   `json:"snapshot"`
				ManifestSHA256 string   `json:"manifest_sha256"`
				Observed       int      `json:"observed_workloads"`
				Issues         []string `json:"issues"`
				Passed         bool     `json:"threshold_met"`
			}
			if parseErr := json.Unmarshal(output.Bytes(), &report); parseErr != nil || report.Snapshot != firstSnapshot ||
				report.ManifestSHA256 != releaseSHA256(raw) || report.Observed != 101 || strings.Contains(output.String(), expected[0].UID) {
				t.Fatalf("invalid verification report: %s; %v", output.String(), parseErr)
			}
			if tc.issue == "" {
				if err != nil || !report.Passed || len(report.Issues) != 0 {
					t.Fatalf("complete snapshot rejected: %+v, %v", report, err)
				}
			} else if err == nil || report.Passed || len(report.Issues) != 1 || report.Issues[0] != tc.issue {
				t.Fatalf("incorrect failure for %q: %+v, %v", tc.issue, report, err)
			}
		})
	}
}
