package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestHybridCapacityMixedEvidence(t *testing.T) {
	revision := strings.Repeat("a", 40)
	now := time.Now().UTC().Add(-time.Second)
	peak := 37.5
	const account, region = "cloud", "region"
	const assetUUID = "ef98ba30-fcee-4200-9dc1-726ae3210069"
	manifest := hybridManifest{Tenant: "t", Project: "p", Revision: revision, Rate: 32, Seconds: 1, Workers: 4, P95MS: 500,
		Cases: []hybridCase{
			{Name: "node", Source: "connector", Connector: "dev", ResourceKind: "kubernetes-node", MinItems: 1, MinMeasured: 1,
				MinCPUMilli: 1500, MinMemoryBytes: 2 << 30, MaxAgeSeconds: 90},
			{Name: "tencent", Source: "public-cloud", Account: account, Provider: provider.TencentCVM, Region: region,
				MinItems: 1, MinMeasured: 1, MaxAgeSeconds: 3600},
			{Name: "linux", Source: "connector", Connector: "site", ResourceKind: "linux-host", SystemUUID: assetUUID,
				MinItems: 1, MinMeasured: 1, MinCPUMilli: 4000, MaxAgeSeconds: 90},
			{Name: "hardware", Source: "redfish", SystemUUID: assetUUID, Account: "bmc", Provider: provider.Redfish, Region: region,
				MinItems: 1, MinCPUMilli: 4000, MinMemoryBytes: 16 << 30, MinStorageBytes: 128 << 30, MaxAgeSeconds: 3600},
		}}
	for _, mode := range []string{"complete", "stale", "incomplete-series", "wrong-provider", "wrong-build", "duplicate-cloud-item", "wrong-system"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-token" ||
					!strings.HasPrefix(r.URL.Path, "/v1/tenants/t/projects/p/") {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				stamp := revision
				if mode == "wrong-build" {
					stamp = strings.Repeat("b", 40)
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set(models.BuildRevisionHeader, stamp)
				var body any
				switch {
				case strings.HasSuffix(r.URL.Path, "/local-connectors/dev"):
					measured := now
					if mode == "stale" {
						measured = now.Add(-3 * time.Minute)
					}
					body = localruntime.Snapshot{
						Connector: localruntime.Connector{Registration: localruntime.Registration{ID: "dev"},
							Status: "online", ObservedAt: &now, LastSeenAt: &now},
						Resources: []localruntime.Resource{{ID: "node", Kind: "kubernetes-node", State: "running",
							CPUMilli: 2000, MemoryBytes: 4 << 30, Utilization: &localruntime.Utilization{
								Source: "kubernetes-metrics", MeasuredAt: measured, WindowMS: 15000, CPUMilli: 300, MemoryBytes: 1 << 30,
							}}},
					}
				case strings.HasSuffix(r.URL.Path, "/local-connectors/site"):
					id := assetUUID
					if mode == "wrong-system" {
						id = "ce88a660-0100-4000-8714-33a6156013f9"
					}
					body = localruntime.Snapshot{
						Connector: localruntime.Connector{Registration: localruntime.Registration{ID: "site"},
							Status: "online", ObservedAt: &now, LastSeenAt: &now},
						Resources: []localruntime.Resource{{ID: "linux-host:" + id, Kind: "linux-host", State: "running",
							CPU: 8, MemoryBytes: 32 << 30, Utilization: &localruntime.Utilization{
								Source: "linux-proc", MeasuredAt: now, WindowMS: 500, CPUMilli: 1500, MemoryBytes: 8 << 30,
							}}},
					}
				case strings.HasSuffix(r.URL.Path, "/governance/idle-instances"):
					if r.URL.Query().Get("account") != account || r.URL.Query().Get("region") != region {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					item := inventory.IdleInstance{Account: account, Provider: provider.TencentCVM, Region: region, ID: "cloud-1", State: "active",
						Evidence: &inventory.IdleEvidenceView{From: now.Add(-provider.IdleWindow), Until: now, Expected: 168, CPU: 168,
							PeriodSeconds: 3600, CPUPeak: &peak, EvidenceSHA256: strings.Repeat("a", 64)}}
					if mode == "incomplete-series" {
						item.Evidence.CPU--
					}
					if mode == "wrong-provider" {
						item.Provider = provider.AlibabaECS
					}
					page := inventory.IdleInstances{Items: []inventory.IdleInstance{item}}
					if mode == "duplicate-cloud-item" && r.URL.Query().Get("cursor") == "" {
						page.Next = "repeat"
					}
					body = page
				case strings.HasSuffix(r.URL.Path, "/assets"):
					if r.URL.Query().Get("kind") != string(provider.BareMetal) || r.URL.Query().Get("account") != "bmc" {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					cores, memory, storage := 8, 32.0, uint64(256<<30)
					body = inventory.Assets{Items: []inventory.Asset{{Account: "bmc", Project: "p", Region: region,
						Provider: provider.Redfish, Kind: provider.BareMetal, ID: assetUUID, State: "observed", ObservedAt: now, LastFullSync: &now,
						BareMetal: &provider.BareMetalDetails{CoreCount: &cores, MemoryGiB: &memory,
							Storage: &provider.BareMetalStorage{SubsystemCount: 1, DriveCount: 1, HealthyDrives: 1, RawCapacityBytes: &storage}}}}}
				default:
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"data": body}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			input, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err = RunHybridCapacity(t.Context(), []string{"t", "p"}, server.URL, "fixture-token", bytes.NewReader(input), &out, server.Client().Transport)
			var report hybridEvidence
			if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
				t.Fatalf("invalid report: %v, run error: %v", decodeErr, err)
			}
			if (mode == "complete") != report.ThresholdMet || (mode == "complete" && err != nil) ||
				(mode != "complete" && !errors.Is(err, errHybridThreshold)) {
				t.Fatalf("mode=%s threshold=%t error=%v", mode, report.ThresholdMet, err)
			}
			if mode == "complete" && (report.After["node"].Measured != 1 || report.After["hardware"].CPUMilli != 8000 ||
				report.After["linux"].Measured != 1 || report.Load[1].Succeeded != 8 || report.Revision.Matched < 30) {
				t.Fatalf("mixed report lost a cohort or capacity measurement: %+v", report)
			}
		})
	}
}
