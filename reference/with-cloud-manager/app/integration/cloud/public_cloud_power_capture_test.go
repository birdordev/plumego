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
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptancePriorityCloudPowerCapture(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			db := dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
				t.Fatal(err)
			}
			fixture := target.fixture()
			fixture.returnStopReceipt = true
			seedPowerDrillData(t, db, fixture, target.parked)
			api := pitrAPI(t, db)
			revision := strings.Repeat("a", 40)
			apiServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(models.BuildRevisionHeader, revision)
				api.ServeHTTP(w, r)
			}))
			defer apiServer.Close()
			remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
			defer remote.Close()
			endpoint, err := url.Parse(remote.URL)
			if err != nil {
				t.Fatal(err)
			}
			transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
			profile := pitrWorkerProfile(t, fixture)
			from := time.Now().UTC().Add(-time.Minute)
			parked := submitFixturePower(t, api, fixture.provider, fixture.region, target.parked, pitrServiceToken, "start",
				"pending-outside-capture", http.StatusAccepted)
			pitrExec(t, db, `UPDATE cmp_operation_tasks SET priority=100 WHERE id=$1`, parked.ID)
			for i, action := range []string{"start", "stop"} {
				op := submitPITRPower(t, api, fixture, action, "observed-"+action)
				scope := cloud.PowerReceiptCaptureTarget{Tenant: "tenant", Project: "project", Operation: op.ID, Case: action,
					Provider: target.provider, Account: op.Account, Region: op.Region, AssetID: op.AssetID, Action: action,
					ProviderVersion: publiccloud.InstancePowerAPIVersion(target.provider), From: from, Until: from.Add(10 * time.Minute)}
				policy := writeCapturePolicy(t, apiServer.URL, revision, &scope)
				capture, err := cloud.NewPowerReceiptCapture(scope)
				if err != nil {
					t.Fatal(err)
				}
				runCaptureWorker(t, db, profile, revision, op.ID, capture, transport)
				var parkedStatus string
				var parkedAttempts int
				if err := db.QueryRowContext(t.Context(), `SELECT status,attempts FROM cmp_operation_tasks WHERE id=$1`, parked.ID).
					Scan(&parkedStatus, &parkedAttempts); err != nil || parkedStatus != "queued" || parkedAttempts != 0 {
					t.Fatalf("capture touched an unrelated task: %s %d %v", parkedStatus, parkedAttempts, err)
				}
				verifyReceiptLossEventPages(t, api, op.ID)
				if fixture.writes.Load() != int32(i+1) {
					t.Fatalf("%s made %d total provider writes", action, fixture.writes.Load())
				}
				var trace, report bytes.Buffer
				if err := capture.WriteTrace(&trace); err != nil {
					t.Fatal(err)
				}
				args := []string{"build-receipt-witness", "tenant", "project", "--policy", policy, "--case", action}
				if err := commands.RunOperationsClient(t.Context(), args, apiServer.URL, pitrServiceToken, &trace, &report, apiServer.Client().Transport); err != nil {
					t.Fatal(err)
				}
				receipt := "fixture-power-receipt"
				if action == "stop" {
					receipt = "fixture-stop-receipt"
				}
				expected := sha256.Sum256([]byte(receipt))
				if strings.Contains(report.String(), receipt) || !strings.Contains(report.String(), hex.EncodeToString(expected[:])) {
					t.Fatal("report did not retain only the expected receipt digest")
				}
			}
		})
	}
}

func runCaptureWorker(t *testing.T, db *sql.DB, profile, revision, operation string, capture *cloud.PowerReceiptCapture, transport http.RoundTripper) {
	t.Helper()
	store, err := cloud.ConfiguredOperationWorkerStore(db, cloud.WorkerConfig{Tenant: "tenant", Pool: "short", PowerWitness: capture})
	if err != nil {
		t.Fatal(err)
	}
	store = store.WithDispatchRevision(revision).WithReadBudgetConnector(func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		return cloud.ConnectPublicCloudOperatorWithReadBudget(ctx, binding, profile, transport, beforeRead)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(ctx, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return cloud.ConnectPublicCloudOperator(ctx, binding, profile, transport)
		})
	}()
	waitPITRDone(t, db, operation)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("capture worker did not stop")
	}
}

func writeCapturePolicy(t *testing.T, base, revision string, scope *cloud.PowerReceiptCaptureTarget) string {
	t.Helper()
	reviewer, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	observer, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	c := map[string]any{"name": scope.Case, "provider": scope.Provider, "account": scope.Account, "region": scope.Region, "action": scope.Action,
		"provider_api_version": scope.ProviderVersion, "expected_status": "succeeded", "require_receipt_loss_readback": true,
		"receipt_loss_witness_public_key": hex.EncodeToString(observer), "target": map[string]string{"resource_kind": "instance", "asset_id": scope.AssetID}}
	policy := map[string]any{"version": 1, "revision": revision, "environment": "tls-fixture", "api_base": base, "tenant": scope.Tenant,
		"project": scope.Project, "from": scope.From, "until": scope.Until, "require_api_revision": true, "require_worker_revision": true,
		"reviewer_public_key": hex.EncodeToString(reviewer), "cases": []any{c}}
	data, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	scope.PolicySHA256 = hex.EncodeToString(digest[:])
	file := filepath.Join(t.TempDir(), "release-policy.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}
