package cloudtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	cloudservice "with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptancePriorityCloudResizeWorkerCapture(t *testing.T) {
	for _, target := range []struct{ vendor, account, region, id string }{
		{provider.TencentCVM, "100000000001", "ap-guangzhou", "ins-fixture"},
		{provider.AlibabaECS, "1000000000000002", "cn-hangzhou", "i-fixture"},
		{provider.HuaweiECS, "1234567890abcdef1234567890abcdef", "cn-north-4", "30000000-0000-4000-8000-000000000010"},
	} {
		for _, source := range []string{"native", "audit"} {
			t.Run(target.vendor+"/"+source, func(t *testing.T) {
				t.Parallel()
				f := &instanceResizeFixture{vpcCreationFixture: vpcCreationFixture{vendor: target.vendor, account: target.account, region: target.region},
					id: target.id, original: "initial.large", target: "target.xlarge"}
				testResizeWorkerCapture(t, f, source)
			})
		}
	}
}

func testResizeWorkerCapture(t *testing.T, f *instanceResizeFixture, source string) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region, volume: "seed-disk", id: "seed-snapshot", class: "standard"},
		f.remoteIdentity(), instanceResizeActor, instanceResizeReviewer)
	client := resizeCaptureFixtureClient(t, f)
	assets, ops := inventory.NewStore(db), operations.NewStore(db)
	key := inventory.Key{Tenant: "tenant", Account: f.vendor, Region: f.region, Kind: provider.Instance}
	claim, err := assets.ClaimWithCredentialRevision(ctx, key, time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, complete, err := assets.ScanPage(ctx, claim, client); err != nil || !complete {
		t.Fatalf("resize target inventory was not committed: %t %v", complete, err)
	}
	project := identity.Scope{Tenant: "tenant", Project: "project"}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, instanceResizeWorkerRevision)
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	from := time.Now().UTC().Add(-time.Second)
	change := provider.InstanceResize{ID: f.id, CurrentType: f.original, TargetType: f.target, AcceptAutoStart: f.vendor == provider.TencentCVM}
	request := operations.InstanceResizeInput{Account: f.vendor, Region: f.region, AssetID: f.id, CurrentType: f.original,
		TargetType: f.target, AcceptAutoStart: change.AcceptAutoStart}
	op, err := ops.SubmitInstanceResize(ctx, instanceResizeActor, project, "capture-resize", 1, request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ops.Approve(ctx, instanceResizeReviewer, project, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	target := cloudservice.ResizeReceiptCaptureTarget{Change: change, Tenant: project.Tenant, Project: project.Project, Operation: op.ID,
		Case: "resize-capture", Provider: f.vendor, Account: f.vendor, Region: f.region, ReceiptSource: source,
		ProviderVersion: publiccloud.InstanceResizeAPIVersion(f.vendor), From: from, Until: from.Add(time.Minute)}
	policy := writeResizeCaptureFixturePolicy(t, server.URL, &target)
	trace := captureFixtureResize(t, db, client, target)
	var result bytes.Buffer
	args := []string{"build-resize-evidence", project.Tenant, project.Project, "--policy", policy, "--case", target.Case}
	if err := commands.RunOperationsClient(ctx, args, server.URL, instanceResizeReviewer, bytes.NewReader(trace), &result, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	if f.sends.Load() != 1 || strings.Contains(result.String(), f.resizeReceipt()) {
		t.Fatal("provider dispatch was repeated or raw receipt was exposed")
	}
}

func resizeCaptureFixtureClient(t *testing.T, f *instanceResizeFixture) *publiccloud.Client {
	t.Helper()
	client, err := resizeFixtureConnector(t, f)(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func resizeFixtureConnector(t *testing.T, f *instanceResizeFixture) func(context.Context, func(context.Context, bool) error) (*publiccloud.Client, error) {
	t.Helper()
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.handle(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, InstanceResizeSizes: []string{f.target}}
	if f.vendor == provider.HuaweiECS {
		cfg.ProjectID, cfg.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
	} else {
		cfg.AccessKeyID, cfg.AccessKeySecret, cfg.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	return func(ctx context.Context, beforeRead func(context.Context, bool) error) (*publiccloud.Client, error) {
		return publiccloud.ConnectWithReadBudget(ctx, f.vendor, cfg, cloudFixtureTransport{endpoint, remote.Client().Transport}, beforeRead)
	}
}

func captureFixtureResize(t *testing.T, db *sql.DB, client *publiccloud.Client, target cloudservice.ResizeReceiptCaptureTarget) []byte {
	t.Helper()
	ctx := t.Context()
	ops := operations.NewStore(db)
	project := identity.Scope{Tenant: target.Tenant, Project: target.Project}
	capture, err := cloudservice.NewResizeReceiptCapture(target)
	if err != nil {
		t.Fatal(err)
	}
	queued, err := ops.Get(ctx, instanceResizeReviewer, project, target.Operation)
	if err != nil || !capture.MatchesQueued(queued) {
		t.Fatalf("resize capture could not pin the approved queued operation: %v", err)
	}
	if _, err := cloudservice.ConfiguredOperationWorkerStore(db, cloudservice.WorkerConfig{Tenant: project.Tenant, Pool: "short", ResizeWitness: capture}); err == nil {
		t.Fatal("resize capture was accepted by the short-operation pool")
	}
	store, err := cloudservice.ConfiguredOperationWorkerStore(db, cloudservice.WorkerConfig{Tenant: project.Tenant, Pool: "long", ResizeWitness: capture})
	if err != nil {
		t.Fatal(err)
	}
	var trace bytes.Buffer
	read := func(ctx context.Context) (operations.Operation, error) {
		settled, err := ops.Get(ctx, instanceResizeReviewer, project, target.Operation)
		if err == nil && settled.Status == "observing" {
			_, err = db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET available_at=clock_timestamp()
				WHERE id=$1 AND status='queued' AND available_at>clock_timestamp()`, target.Operation)
		}
		return settled, err
	}
	run := func(ctx context.Context) error {
		return store.WithDispatchRevision(instanceResizeWorkerRevision).RunWorker(ctx,
			func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error) {
				return client.InstanceOperator(), nil
			})
	}
	if err := capture.Run(ctx, read, run, &trace); err != nil {
		t.Fatal(err)
	}
	waitPITRDone(t, db, target.Operation)
	return trace.Bytes()
}

func writeResizeCaptureFixturePolicy(t *testing.T, base string, target *cloudservice.ResizeReceiptCaptureTarget) string {
	t.Helper()
	key, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	policy := map[string]any{"version": 1, "revision": instanceResizeWorkerRevision, "environment": "resize-capture-fixture",
		"tenant": target.Tenant, "project": target.Project, "api_base": base, "from": target.From, "until": target.Until,
		"reviewer_public_key": hex.EncodeToString(key), "require_api_revision": true, "require_worker_revision": true,
		"cases": []any{resizeCapturePolicyCase(*target)}}
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	target.PolicySHA256 = hex.EncodeToString(digest[:])
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func resizeCapturePolicyCase(target cloudservice.ResizeReceiptCaptureTarget) map[string]any {
	return map[string]any{"name": target.Case, "provider": target.Provider, "account": target.Account, "region": target.Region,
		"provider_api_version": target.ProviderVersion, "action": "resize-instance", "expected_status": "succeeded",
		"target":          map[string]string{"resource_kind": "instance", "asset_id": target.Change.ID},
		"instance_resize": map[string]string{"current_type": target.Change.CurrentType, "target_type": target.Change.TargetType, "receipt_source": target.ReceiptSource}}
}
