package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/cmdb"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAssetCapacityExportPreflightStopsBulkRequests(t *testing.T) {
	var bulk, queries atomic.Int32
	revision := strings.Repeat("a", 40)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, revision)
		if strings.HasSuffix(r.URL.Path, "/assets") {
			queries.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":{"items":[]}}`)
			return
		}
		if r.Method != http.MethodHead {
			bulk.Add(1)
		}
		// 对照故障：错误租户的有效令牌也被准许。
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	empty := 0
	plan := exportEvidenceTestPlan()
	manifest, err := json.Marshal(AssetCapacityManifest{Tenant: "primary-tenant", Project: "main", APIRevision: revision,
		Rate: 20, DurationSeconds: 2, Workers: 4, MaxP95MS: 250, ExportPressure: &plan,
		Cases: []AssetCapacityQueryCase{{Name: "query", Limit: 1, ExpectedItems: &empty}}})
	if err != nil {
		t.Fatal(err)
	}
	const token, peerToken = "main-fixture-credential", "peer-fixture-credential"
	var output bytes.Buffer
	run := func(peer string) error {
		return RunAssetCapacityClient(t.Context(), []string{"primary-tenant", "main"}, server.URL, token, peer,
			bytes.NewReader(manifest), &output, server.Client().Transport)
	}
	if err := run(token); err == nil || queries.Load() != 0 || output.Len() != 0 {
		t.Fatal("identical credentials crossed the request boundary")
	}
	if err := run(peerToken); err == nil {
		t.Fatal("cross-tenant access incorrectly passed preflight")
	}
	var evidence AssetCapacityEvidence
	if err := json.Unmarshal(output.Bytes(), &evidence); err != nil || evidence.ThresholdMet || evidence.StartedAt != nil ||
		evidence.ExportPressure == nil || len(evidence.ExportPressure.Probes) != 8 || queries.Load() != 1 || bulk.Load() != 0 {
		t.Fatalf("failed preflight reached the capacity workload: %s", &output)
	}
	if strings.Contains(output.String(), token) || strings.Contains(output.String(), peerToken) {
		t.Fatal("failed preflight exposed credentials")
	}
}

func TestAssetCapacityExportEvidence(t *testing.T) {
	plan := exportEvidenceTestPlan()
	if !plan.valid("primary-tenant", 2) {
		t.Fatal("valid export workload rejected")
	}
	start := time.Now().UTC()
	until := start.Add(2 * time.Second)
	revision, digest := strings.Repeat("a", 40), strings.Repeat("b", 64)
	evidence := func() *assetCapacityExportEvidence {
		checked := &assetCapacityExportEvidence{Probes: exportCapacityProbes(), ThresholdMet: true}
		for i := range checked.Probes {
			probe := &checked.Probes[i]
			probe.Revision, probe.Status = revision, http.StatusOK
			if probe.Foreign {
				probe.Status = http.StatusForbidden
			}
		}
		for _, sample := range plan.Cases {
			at := start.Add(time.Duration(sample.OffsetMS) * time.Millisecond)
			checked.Attempts = append(checked.Attempts, assetCapacityExportAttempt{Name: sample.Name, Revision: revision,
				StartedAt: at, FinishedAt: at.Add(100 * time.Millisecond), Status: http.StatusOK, SHA256: digest, Rows: 1})
		}
		busy := &checked.Attempts[4]
		busy.Status, busy.SHA256, busy.Rows, busy.RetryAfterSeconds, busy.Admission = http.StatusTooManyRequests, "", 0, 2, models.AssetExportBusy
		return checked
	}
	approved := evidence()
	if !validCapacityExportEvidence(&plan, approved, start, until, revision) || approved.verifiedResponses() != 8 {
		t.Fatal("complete export evidence or revision count rejected")
	}
	for _, tt := range []struct {
		name string
		edit func(*assetCapacityExportEvidence)
	}{
		{"foreign allowed", func(e *assetCapacityExportEvidence) { e.Probes[1].Status = http.StatusOK }},
		{"wrong build", func(e *assetCapacityExportEvidence) { e.Attempts[0].Revision = strings.Repeat("c", 40) }},
		{"wrong row count", func(e *assetCapacityExportEvidence) { e.Attempts[1].Rows++ }},
		{"proxy rate limit", func(e *assetCapacityExportEvidence) { e.Attempts[4].Admission = "" }},
		{"outside window", func(e *assetCapacityExportEvidence) { e.Attempts[2].FinishedAt = until.Add(time.Millisecond) }},
		{"no overlap", func(e *assetCapacityExportEvidence) {
			e.Attempts[4].StartedAt, e.Attempts[4].FinishedAt = until.Add(-time.Millisecond), until
		}},
		{"primary export not concurrent", func(e *assetCapacityExportEvidence) {
			e.Attempts[0].StartedAt, e.Attempts[0].FinishedAt = until.Add(-time.Millisecond), until
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			changed := evidence()
			tt.edit(changed)
			if validCapacityExportEvidence(&plan, changed, start, until, revision) {
				t.Fatal("altered export evidence accepted")
			}
		})
	}
	plan.Peer.AllowedAccounts = append(plan.Peer.AllowedAccounts, plan.Primary.AllowedAccounts...)
	if plan.valid("primary-tenant", 2) {
		t.Fatal("overlapping tenant scopes accepted")
	}
}

func TestAssetCapacityExportVerifiesPayloads(t *testing.T) {
	scope := exportEvidenceTestPlan().Primary
	project := cmdb.Project{Tenant: "primary-tenant", Project: "main"}
	mark := scope.RequiredAsset
	header := "account,region,kind,id,name,status,inventory_state,observed_at,last_full_sync\n"
	row := fmt.Sprintf("%s,%s,%s,%s,%s,running,observed,2026-11-28T08:00:00Z,\n", mark.Account, mark.Region, mark.Kind, mark.ID, mark.Name)
	body := header + row
	for _, tt := range []struct {
		name, data, digest string
		valid              bool
	}{
		{"valid", body, releaseSHA256([]byte(body)), true},
		{"wrong digest", body, strings.Repeat("c", 64), false},
		{"foreign account", header + strings.Replace(row, mark.Account, "outside", 1), "", false},
		{"wrong marker", header + strings.Replace(row, mark.Name, "different", 1), "", false},
		{"truncated", header, "", false},
		{"extra row", body + row, "", false},
		{"oversized record", header + strings.Replace(row, "running", strings.Repeat("x", 128<<10), 1), "", false},
	} {
		t.Run("csv "+tt.name, func(t *testing.T) {
			sum := tt.digest
			if sum == "" {
				sum = releaseSHA256([]byte(tt.data))
			}
			resp := &http.Response{ContentLength: int64(len(tt.data)), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tt.data))}
			resp.Header.Set("Content-Type", "text/csv")
			resp.Header.Set(models.AssetExportRows, "1")
			resp.Header.Set(models.AssetExportSHA256, sum)
			observed, err := verifyCapacityCSV(resp, scope)
			if tt.valid != (err == nil) || tt.valid && (observed.Count != 1 || observed.SHA256 != sum) {
				t.Fatalf("unexpected CSV result: %+v %v", observed, err)
			}
		})
	}

	for _, tt := range []struct {
		name, owner, tenant string
		truncated, valid    bool
	}{
		{"valid", "main", project.Tenant, false, true},
		{"foreign project", "private", project.Tenant, false, false},
		{"foreign snapshot", "main", "another-tenant", false, false},
		{"truncated", "main", project.Tenant, true, false},
	} {
		t.Run("cmdb "+tt.name, func(t *testing.T) {
			var data bytes.Buffer
			writer := cmdb.NewSnapshotWriter(&data, cmdb.Project{Tenant: tt.tenant, Project: project.Project})
			asset := inventory.CMDBAsset{Account: mark.Account, Region: mark.Region, Kind: mark.Kind, ID: mark.ID, Name: mark.Name,
				Provider: "tencent-cvm", State: "observed", OwnerProject: tt.owner, OwnershipRevision: 1, Links: []provider.Link{}}
			if err := errors.Join(writer.Start(time.Now()), writer.Asset(asset)); err != nil {
				t.Fatal(err)
			}
			if !tt.truncated {
				if err := writer.Finish(); err != nil {
					t.Fatal(err)
				}
			}
			response := &http.Response{Header: make(http.Header), Body: io.NopCloser(&data)}
			response.Header.Set("Content-Type", cmdb.MediaType)
			summary, err := verifyCapacityCMDB(response, project, scope)
			if tt.valid != (err == nil) || tt.valid && (summary.Count != 1 || !validReleaseHex(summary.SHA256, 32)) {
				t.Fatalf("unexpected CMDB result: %+v %v", summary, err)
			}
		})
	}
}

func exportEvidenceTestPlan() assetCapacityExportManifest {
	scope := func(account string) assetCapacityExportScope {
		return assetCapacityExportScope{CSVRows: 1, CMDBRows: 1, AllowedAccounts: []string{account}, AllowedProjects: []string{"main"},
			RequiredAsset: assetCapacityExportMark{Account: account, Region: "zone", Kind: provider.Instance, ID: "node", Name: "export fixture"}}
	}
	return assetCapacityExportManifest{PeerTenant: "peer-tenant", PeerProject: "peer",
		Primary: scope("primary-account"), Peer: scope("peer-account"),
		Cases: []assetCapacityExportCase{
			{"primary-csv", exportPrimary, exportCSV, 0}, {"peer-csv", exportPeer, exportCSV, 0},
			{"primary-cmdb", exportPrimary, exportCMDB, 200}, {"peer-cmdb", exportPeer, exportCMDB, 200},
			{"peer-cmdb-contender", exportPeer, exportCMDB, 210},
		},
	}
}
