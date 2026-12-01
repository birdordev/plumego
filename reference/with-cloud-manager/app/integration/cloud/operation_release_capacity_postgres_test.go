package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptancePriorityCloudCapacityReleaseEvidence(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
				t.Fatal(err)
			}
			fixture := target.fixture()
			seedPowerDrillData(t, db, fixture, target.parked)
			pitrExec(t, db, `WITH scope AS (
				INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
				VALUES ('tenant',$1,$2,'volume',1,now()) RETURNING scope_id
			) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
			SELECT scope_id,$3,'fixture-volume','available',1 FROM scope`, fixture.provider, fixture.region, fixture.volumeID())
			store := inventory.NewStore(db)
			// First settle the in-flight scan in the seed data, then use two fresh scans to
			// verify the approval window.
			scanCapacityReleaseInventory(t, store, fixture, target.parked, 1)
			var since time.Time
			if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&since); err != nil {
				t.Fatal(err)
			}
			pitrExec(t, db, `INSERT INTO cmp_inventory_schedules(tenant_id,account_id,region,kind,interval_seconds,next_at)
				SELECT tenant_id,account_id,region,kind,300,clock_timestamp()+interval '5 minutes' FROM cmp_inventory_scopes WHERE kind='instance';`)
			scanCapacityReleaseInventory(t, store, fixture, target.parked, 2)
			remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
			defer remote.Close()
			endpoint, err := url.Parse(remote.URL)
			if err != nil {
				t.Fatal(err)
			}
			stop := startPITRWorker(t, db, capacityVolumeWorkerProfile(t, fixture), "dispatch", cloudFixtureTransport{endpoint, remote.Client().Transport})
			defer stop()
			api := pitrAPI(t, db)
			var substitute, omitWorkerEvidence, omitTargetEvidence, omitResourceEvidence atomic.Bool
			dispatchReady := make(chan struct{})
			revision := strings.Repeat("a", 40)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					select {
					case <-dispatchReady:
					case <-r.Context().Done():
						return
					}
				}
				w.Header().Set(models.BuildRevisionHeader, revision)
				replaceHash := substitute.Load() && r.URL.Query().Get("operation_ids_sha256") == "true"
				dropAssessment := omitWorkerEvidence.Load() && r.URL.Query().Get("worker_revision") == revision
				dropTargets := omitTargetEvidence.Load() && r.URL.Query().Get("operation_targets_sha256") == "true"
				dropResources := omitResourceEvidence.Load() && r.URL.Query().Get("operation_resources_sha256") == "true"
				if !replaceHash && !dropAssessment && !dropTargets && !dropResources {
					api.ServeHTTP(w, r)
					return
				}
				response := httptest.NewRecorder()
				api.ServeHTTP(response, r)
				var report struct {
					Data operations.LatencyReport `json:"data"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil || response.Code != 200 ||
					report.Data.Summary.Accepted != 1 || report.Data.OperationIDsSHA256 == "" {
					t.Error("unexpected live cohort response")
					w.WriteHeader(500)
					return
				}
				if replaceHash {
					report.Data.OperationIDsSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("substituted-operation")))
				}
				if dropAssessment {
					report.Data.WorkerRevisionEvidence = nil
				}
				if dropTargets {
					report.Data.OperationTargetsSHA256 = ""
				}
				if dropResources {
					report.Data.OperationResourcesSHA256 = ""
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(report); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			capacity, id, dispatch := runCapacityReleaseWorkloads(t, db, server, fixture, since, revision, dispatchReady)
			stop()
			op, err := operations.NewStore(db).Get(ctx, pitrServiceToken, identity.Scope{Tenant: "tenant", Project: "project"}, id)
			if err != nil || op.Status != "succeeded" || op.VolumeID != fixture.volumeID() || fixture.volumeWrites.Load() != 1 {
				t.Fatalf("submitted operation did not converge exactly once: %s %v", op.Status, err)
			}
			var until time.Time
			if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&until); err != nil {
				t.Fatal(err)
			}
			args, evidence := operationReleaseFixture(t, server.URL, target.provider, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &capacity})
			verifyCapacityRelease(t, server, args, evidence, "")
			checkSignedCapacityTargetBinding(t, server, target.provider, op, capacity, until, &omitTargetEvidence)
			checkSignedCapacityResourceBinding(t, server, target.provider, op, capacity, until, &omitResourceEvidence)
			checkSignedCapacityAdmissionTimeline(t, server, target.provider, op, capacity, until)
			substitute.Store(true)
			verifyCapacityRelease(t, server, args, evidence, "capacity_operation_set_mismatch")
			substitute.Store(false)
			pitrExec(t, db, `UPDATE cmp_instance_operation_events SET dispatch_worker_revision=$1
				WHERE operation_id=$2 AND status='applying'`, revision, id)
			strict := capacity
			strict.WorkerRevision = revision
			strictArgs, strictEvidence := operationReleaseFixture(t, server.URL, target.provider, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &strict})
			verifyCapacityRelease(t, server, strictArgs, strictEvidence, "")
			omitWorkerEvidence.Store(true)
			verifyCapacityRelease(t, server, strictArgs, strictEvidence, "capacity_worker_revision_unverified")
			omitWorkerEvidence.Store(false)
			pitrExec(t, db, `UPDATE cmp_instance_operation_events SET dispatch_worker_revision=NULL
				WHERE operation_id=$1 AND status='applying'`, id)
			verifyCapacityRelease(t, server, strictArgs, strictEvidence, "capacity_worker_revision_unverified")
			bad := capacity
			bad.AssetReport = bytes.Replace(bad.AssetReport, []byte(server.URL), []byte("https://different.example.test"), 1)
			badArgs, badEvidence := operationReleaseFixture(t, server.URL, target.provider, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &bad})
			verifyCapacityRelease(t, server, badArgs, badEvidence, "asset_report_mismatch")
			checkSignedCapacityRepeat(t, server, target.provider, op, capacity, until)
			checkSignedCapacityInventoryWindow(t, server, target.provider, op, capacity, until)
			checkSignedCapacityDispatch(t, server, target.provider, op, capacity, until)
			checkSignedCapacityDispatchScopes(t, server, target.provider, op, capacity, until, dispatch)
			checkSignedWorkloadAPIRevision(t, server, target.provider, op, capacity, until, revision)
			path := filepath.Join(args[6], "admission-report.json")
			if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
			verifyCapacityRelease(t, server, args, evidence, "capacity_archive_unverified")
			checkSignedCapacityInventoryContinuity(t, db, server, fixture, target.parked, op, capacity, since, until)
		})
	}
}

func capacityVolumeWorkerProfile(t *testing.T, f *powerFixture) string {
	t.Helper()
	profile := cloud.PublicCloudProfile{Ref: "fixture/pitr", Config: publiccloud.Config{
		Regions: []string{f.region}, AccountID: f.account, AllowVolumeChanges: true,
	}}
	if f.provider == provider.HuaweiECS {
		profile.ProjectID, profile.IAMToken = f.project, f.token
	} else {
		profile.AccessKeyID, profile.AccessKeySecret, profile.SecurityToken = f.key, f.secret, f.session
	}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func scanCapacityReleaseInventory(t *testing.T, store inventory.Store, fixture *powerFixture, parked string, rounds int) {
	t.Helper()
	key := inventory.Key{Tenant: "tenant", Account: fixture.provider, Region: fixture.region, Kind: provider.Instance}
	discovery := freshnessDiscovery{objects: []provider.Object{
		{ID: fixture.instance, Name: "fixture-instance", Status: "stopped"},
		{ID: parked, Name: "fixture-instance", Status: "stopped"},
	}}
	for range rounds {
		claim := startFreshnessScan(t, store, key)
		if _, done, err := store.ScanPage(t.Context(), claim, discovery); err != nil || !done {
			t.Fatalf("could not complete release inventory scan: done=%t error=%v", done, err)
		}
	}
}

func checkSignedCapacityRepeat(t *testing.T, server *httptest.Server, vendor string, op operations.Operation, capacity capacityReleaseFixture, until time.Time) {
	t.Helper()
	legacy := capacity
	legacy.AssetReport = bytes.ReplaceAll(capacity.AssetReport, []byte(`"`+inventory.FreshnessRepeatWindowBasis+`"`), []byte(`"scan_started_and_completed"`))
	legacyArgs, legacyEvidence := operationReleaseFixture(t, server.URL, vendor, op, legacy.From, until, operationReleaseFixtureOptions{Capacity: &legacy})
	verifyCapacityRelease(t, server, legacyArgs, legacyEvidence, "asset_report_mismatch")

	var report commands.AssetCapacityEvidence
	if err := json.Unmarshal(capacity.AssetReport, &report); err != nil {
		t.Fatal(err)
	}
	after := report.Inventory.Rounds[len(report.Inventory.Rounds)-1]
	if summary := after.Providers[0].Sample.RepeatSummary; summary == nil || summary.CompletedTwice != 1 {
		t.Fatalf("capacity report did not capture completed scans: %+v", summary)
	} else {
		summary.CompletedTwice, summary.CompletedOnce = 0, 1
	}
	assetJSON, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	capacity.AssetReport = assetJSON
	args, evidence := operationReleaseFixture(t, server.URL, vendor, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &capacity})
	verifyCapacityRelease(t, server, args, evidence, "asset_report_mismatch")
}

func checkSignedCapacityInventoryWindow(t *testing.T, server *httptest.Server, vendor string, op operations.Operation,
	capacity capacityReleaseFixture, until time.Time,
) {
	t.Helper()
	var report commands.AssetCapacityEvidence
	if err := json.Unmarshal(capacity.AssetReport, &report); err != nil {
		t.Fatal(err)
	}
	rounds := report.Inventory.Rounds
	baseline := rounds[0].Providers[0].Sample.AsOf
	for i := 1; i < len(rounds)-1; i++ {
		// Keep the incremental relationships and already-approved scope digests, moving only the
		// in-payload database observation ahead of the payload.
		elapsed := capacity.From.Sub(baseline) * time.Duration(i) / time.Duration(len(rounds)-1)
		rounds[i].Providers[0].Sample.AsOf = baseline.Add(elapsed)
	}
	assetJSON, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	capacity.AssetReport = assetJSON
	args, evidence := operationReleaseFixture(t, server.URL, vendor, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &capacity})
	verifyCapacityRelease(t, server, args, evidence, "asset_report_mismatch")
}

func runCapacityReleaseWorkloads(t *testing.T, db *sql.DB, server *httptest.Server, fixture *powerFixture, since time.Time,
	revision string, dispatchReady chan<- struct{},
) (capacityReleaseFixture, string, []byte) {
	t.Helper()
	const duration = 1
	start := time.Now().UTC().Add(2 * time.Second).Truncate(time.Microsecond)
	cohort := latencyGateFixtureCase(fixture.provider, fixture.provider)
	cohort.Action = "attach-volume"
	cohort.Region, cohort.MinimumAccepted, cohort.MinimumSuccessBPS = fixture.region, 1, 10000
	cohort.Queue.MaximumP95MS, cohort.Convergence.MaximumP95MS = latencyGateNumber(12000), latencyGateNumber(22000)
	count := 2
	assets, err := json.Marshal(commands.AssetCapacityManifest{Tenant: "tenant", Project: "project", APIRevision: revision, Workers: 2, Rate: 5,
		DurationSeconds: duration, MaxP95MS: 1000,
		Cases: []commands.AssetCapacityQueryCase{{Name: "instances", Kind: provider.Instance, Account: fixture.provider, Limit: 5, ExpectedItems: &count}},
		Inventory: &commands.AssetCapacityInventoryManifest{RepeatSince: &since, Scopes: []inventory.FreshnessScopeKey{{Provider: fixture.provider,
			Account: fixture.provider, Region: fixture.region, Kind: "instance"}}},
		Operations: &commands.AssetCapacityOperationsManifest{StartAt: start, SettleSeconds: 22, Cases: []commands.OperationLatencyGateCase{cohort}}})
	if err != nil {
		t.Fatal(err)
	}
	item := operations.Input{Account: fixture.provider, Region: fixture.region, AssetID: fixture.instance, Action: cohort.Action,
		VolumeID: fixture.volumeID(), VolumeRevision: 1}
	if fixture.provider == provider.HuaweiECS {
		item.Device = "/dev/sdf"
	}
	expected := map[string]any{"account": item.Account, "region": item.Region, "action": item.Action, "asset_id": item.AssetID,
		"resource_kind": provider.Instance, "volume_id": item.VolumeID}
	admission, err := json.Marshal(map[string]any{
		"api_base": server.URL, "api_revision": revision, "tenant": "tenant", "project": "project", "start_at": start,
		"duration_seconds": duration, "requests_per_second": 1, "workers": 1,
		"cases": []map[string]any{{"name": "single", "maximum_p95_ms": 1000}},
		"requests": []map[string]any{{"case": "single", "command": "submit", "idempotency_key": "release-capacity", "if_match": 1,
			"body": item, "expected_operations": []map[string]any{expected}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var dispatch bytes.Buffer
	joinDispatch := startCapacityDispatchFixture(t, db, fixture, start, &dispatch, dispatchReady)
	var assetReport, admissionReport bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- commands.RunGovernanceClient(t.Context(), []string{"asset-capacity", "tenant", "project"}, server.URL, pitrServiceToken,
			bytes.NewReader(assets), &assetReport, server.Client().Transport)
	}()
	admissionErr := commands.RunOperationsClient(t.Context(), []string{"measure-admission", "tenant", "project"}, server.URL, pitrServiceToken,
		bytes.NewReader(admission), &admissionReport, server.Client().Transport)
	assetErr := <-done
	joinDispatch()
	if assetErr != nil || admissionErr != nil {
		t.Fatalf("mixed workload failed: assets=%s %v admission=%s %v", &assetReport, assetErr, &admissionReport, admissionErr)
	}
	var report struct {
		Samples []struct {
			OperationIDs []string `json:"operation_ids"`
		} `json:"samples"`
	}
	if err := json.Unmarshal(admissionReport.Bytes(), &report); err != nil || len(report.Samples) != 1 || len(report.Samples[0].OperationIDs) != 1 {
		t.Fatalf("missing accepted operation: %v", err)
	}
	return capacityReleaseFixture{From: start, Until: start.Add(duration * time.Second), AssetWorkload: assets, AdmissionWorkload: admission,
		AssetReport: assetReport.Bytes(), AdmissionReport: admissionReport.Bytes()}, report.Samples[0].OperationIDs[0], dispatch.Bytes()
}

const unrelatedCapacityDispatchAccount = "fixture-unrelated-dispatch-account"

func startCapacityDispatchFixture(t *testing.T, db *sql.DB, fixture *powerFixture, start time.Time, output *bytes.Buffer, ready chan<- struct{}) func() {
	t.Helper()
	pitrExec(t, db, `INSERT INTO cmp_projects VALUES ('tenant','dispatch-other')`)
	pitrExec(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('tenant',$1,'dispatch-other',$2,'fixture-unrelated-remote','fixture/unrelated','read_only')`, unrelatedCapacityDispatchAccount, fixture.provider)
	pitrExec(t, db, `INSERT INTO cmp_inventory_schedules (tenant_id, account_id, region, kind, interval_seconds, next_at)
		VALUES ('tenant',$1,$2,'instance',300,$3)`, unrelatedCapacityDispatchAccount, fixture.region, start)
	pitrExec(t, db, `UPDATE cmp_inventory_schedules SET next_at=$1 WHERE (tenant_id,account_id,region,kind)=('tenant',$2,$3,'instance')`,
		start, fixture.provider, fixture.region)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		timer := time.NewTimer(time.Until(start.Add(10 * time.Millisecond)))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			done <- ctx.Err()
			return
		case <-timer.C:
		}
		logClaim := cloud.InventoryDispatchLogger(output)
		var claims int
		store := controller.NewStore(db).WithDispatchObserver(func(observation controller.DispatchObservation) {
			logClaim(observation)
			claims++
			if claims == 2 {
				close(ready)
			}
		})
		done <- store.Run(ctx, func(context.Context, controller.Task) (controller.Publish, error) { return nil, nil })
	}()
	return func() {
		t.Helper()
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}

func verifyCapacityRelease(t *testing.T, server *httptest.Server, args []string, evidence []byte, issue string) json.RawMessage {
	t.Helper()
	var output bytes.Buffer
	err := commands.RunOperationsClient(t.Context(), args, server.URL, pitrServiceToken, bytes.NewReader(evidence), &output, server.Client().Transport)
	var report struct {
		Passed   bool `json:"passed"`
		Capacity *struct {
			Passed   bool            `json:"passed"`
			Dispatch json.RawMessage `json:"inventory_dispatch"`
		} `json:"capacity"`
	}
	if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || report.Capacity == nil || report.Passed != (issue == "") ||
		report.Capacity.Passed != report.Passed || (err == nil) != report.Passed || !strings.Contains(output.String(), issue) ||
		strings.Contains(output.String(), pitrServiceToken) {
		t.Fatalf("expected capacity issue %q, report=%s err=%v", issue, &output, err)
	}
	return report.Capacity.Dispatch
}
