package apitest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLiveNativeLNMPProvisionConsole(t *testing.T) {
	testLiveNativeLNMPProvisionConsole(t, "PLUMEGO_LNMP_PROVISION_CONSOLE_PROFILE", false)
}

func TestLiveNativeLNMPProvisionResumeConsole(t *testing.T) {
	testLiveNativeLNMPProvisionConsole(t, "PLUMEGO_LNMP_RESUME_CONSOLE_PROFILE", true)
}

func testLiveNativeLNMPProvisionConsole(t *testing.T, fixture string, resume bool) {
	t.Helper()
	profile := os.Getenv(fixture)
	if profile == "" {
		t.Skipf("set %s inside a disposable Ubuntu systemd fixture", fixture)
	}
	profileData, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	before, err := delivery.PlanNativeLNMPProvision(t.Context(), profile)
	if err != nil || !before.Valid() {
		t.Fatalf("fixture must target an unprovisioned site: %v", err)
	}
	var databaseDir string
	if resume {
		var provision delivery.NativeLNMPProvisionProfile
		var database delivery.NativeLNMPDatabaseBootstrap
		var site delivery.NativeLNMPProfile
		if err := delivery.DecodeFile(profile, &provision); err != nil {
			t.Fatal(err)
		}
		if err := delivery.DecodeFile(provision.Database, &database); err != nil {
			t.Fatal(err)
		}
		if err := delivery.DecodeFile(database.Site, &site); err != nil {
			t.Fatal(err)
		}
		databaseDir = site.MySQLData
	}
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	const successID = "00000000-0000-4000-8000-000000000084"
	const route = editConnector + "/lnmp-provision"
	const operations = editConnector + "/operations/"
	root := t.TempDir()
	token, config, journal := filepath.Join(root, "token"), filepath.Join(root, "agent.json"), filepath.Join(root, "journal")
	profile = filepath.Join(root, "provision.json")
	for name, data := range map[string][]byte{token: []byte(tokens["agent"]), profile: profileData,
		config: []byte(workspaceJSON(t, map[string]any{"token_file": token, "native_lnmp_provision_profiles": []string{profile},
			"operation_workers": 1, "operation_journal": journal}))} {
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	var lostReceipt atomic.Bool
	var authorizationCalls atomic.Int32
	var interrupted atomic.Bool
	var interruptedAgain atomic.Bool
	var continuationCalls atomic.Int32
	var firstLease atomic.Pointer[string]
	var resumed atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == operations+successID+"/authorize" {
			if resume {
				body, err := io.ReadAll(r.Body)
				if err := errors.Join(err, r.Body.Close()); err != nil {
					t.Error("read fixture authorization")
					http.Error(w, "could not read authorization", http.StatusBadRequest)
					return
				}
				var input struct {
					Lease string `json:"lease"`
					Mode  string `json:"mode"`
				}
				if err := json.Unmarshal(body, &input); err != nil {
					t.Error("decode fixture authorization")
					http.Error(w, "could not decode authorization", http.StatusBadRequest)
					return
				}
				firstLease.CompareAndSwap(nil, &input.Lease)
				r.Body = io.NopCloser(bytes.NewReader(body))
				_, err = os.Lstat(databaseDir)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Error("check fixture database directory")
					http.Error(w, "could not inspect database directory", http.StatusInternalServerError)
					return
				}
				if err == nil && interrupted.CompareAndSwap(false, true) {
					http.Error(w, "injected interruption after database publication", http.StatusForbidden)
					return
				}
				if input.Mode == "resume-lnmp-provision" {
					if input.Lease == *firstLease.Load() {
						t.Error("resumed execution received the old lease")
					}
					if continuationCalls.Add(1) == 2 && interruptedAgain.CompareAndSwap(false, true) {
						http.Error(w, "injected repeated interruption at the bundle checkpoint", http.StatusForbidden)
						return
					}
				}
			}
			response := httptest.NewRecorder()
			app.ServeHTTP(response, r)
			if response.Code == http.StatusOK {
				authorizationCalls.Add(1)
			}
			for key, values := range response.Header() {
				w.Header()[key] = values
			}
			w.WriteHeader(response.Code)
			if _, err := response.Body.WriteTo(w); err != nil {
				t.Error(err)
			}
			return
		}
		if r.Method == http.MethodPut && r.URL.Path == operations+successID+"/receipt" &&
			(!resume || resumed.Load()) && lostReceipt.CompareAndSwap(false, true) {
			http.Error(w, "injected transport failure", http.StatusServiceUnavailable)
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	send := func(method, path, actor string, value any, status int, result any) {
		t.Helper()
		var raw string
		if value != nil {
			raw = workspaceJSON(t, value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, actor, response.Code, status, response.Body)
		}
		if result != nil {
			testsupport.DecodeProjectData(t, response, result)
		}
	}
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	stop := watchLocalRuntimeFixture(t, server, config, os.Stderr)
	target, err := before.Target()
	if err != nil {
		t.Fatal(err)
	}
	awaitLiveConnectorWorkflow(t, "provisioning catalog", func() bool {
		var catalog map[string]delivery.NativeLNMPProvisionTarget
		send(http.MethodGet, route+"-targets", "admin", nil, 200, &catalog)
		return catalog[target.Identity] == target
	})
	item := route + "-preflights/" + successID
	send(http.MethodPost, route+"-preflights", "admin",
		map[string]string{"id": successID, "profile": target.Identity, "generation": target.Generation}, 201, nil)
	var preview localruntime.ConnectorPreflightState
	awaitLiveConnectorWorkflow(t, "provisioning preflight", func() bool {
		send(http.MethodGet, item, "admin", nil, 200, &preview)
		if preview.Status == "unavailable" || preview.Status == "ineligible" {
			t.Fatalf("site refused provisioning preflight: %s", preview.Status)
		}
		return preview.Status == "ready" && preview.Plan != nil
	})
	var summary delivery.NativeLNMPProvisionPlan
	if err := json.Unmarshal([]byte(preview.Plan.Manifest), &summary); err != nil || !summary.Valid() || summary.SHA256 != before.SHA256 {
		t.Fatalf("unexpected site preview: %v", err)
	}
	send(http.MethodPost, strings.TrimSuffix(operations, "/"), "admin", localruntime.OperationInput{ID: successID, Plan: *preview.Plan}, 400, nil)
	send(http.MethodPost, item+"/submit", "admin", map[string]string{"sha256": strings.Repeat("a", 64)}, 409, nil)
	send(http.MethodPost, item+"/submit", "admin", map[string]string{"sha256": preview.Plan.SHA256}, 201, nil)
	review := localruntime.OperationReview{SHA256: preview.Plan.SHA256, Action: "approve"}
	send(http.MethodPut, operations+successID+"/review", "admin", review, 403, nil)
	resumeReview := localruntime.OperationReview{SHA256: preview.Plan.SHA256, Action: "resume-lnmp-provision"}
	if resume {
		send(http.MethodPut, operations+successID+"/review", "reviewer", resumeReview, 409, nil)
	}
	send(http.MethodPut, operations+successID+"/review", "reviewer", review, 200, nil)
	var originalDatabase os.FileInfo
	if resume {
		waitForProvisionFixture(t, "database checkpoint before interruption", func() bool {
			var operation localruntime.Operation
			send(http.MethodGet, operations+successID, "admin", nil, 200, &operation)
			return operation.Status == "uncertain" && operation.Receipt != nil && operation.Receipt.State == "lnmp_provision_bundle"
		})
		stop()
		if !interrupted.Load() || firstLease.Load() == nil {
			t.Fatal("fixture did not interrupt the original authorized operation")
		}
		originalDatabase, err = os.Stat(databaseDir)
		if err != nil {
			t.Fatal(err)
		}
		send(http.MethodPut, operations+successID+"/review", "admin", resumeReview, 403, nil)
		send(http.MethodPut, operations+successID+"/review", "reviewer", review, 409, nil)
		var approved localruntime.Operation
		approveContinuation := func() {
			t.Helper()
			send(http.MethodPut, operations+successID+"/review", "reviewer", resumeReview, 200, &approved)
			send(http.MethodPut, operations+successID+"/review", "reviewer", resumeReview, 200, nil)
			if approved.Status != "approved" || approved.WriteAuthorizedAt == nil || approved.ClaimUntil != nil ||
				approved.ID != successID || approved.Plan != *preview.Plan {
				t.Fatal("resume approval did not preserve the original plan and clear its old claim")
			}
		}
		approveContinuation()
		send(http.MethodPost, operations+successID+"/authorize", "agent",
			map[string]string{"sha256": approved.Plan.SHA256, "lease": *firstLease.Load(), "mode": resumeReview.Action}, 409, nil)
		stopRetry := watchLocalRuntimeFixture(t, server, config, os.Stderr)
		waitForProvisionFixture(t, "second interruption at the same checkpoint", func() bool {
			var operation localruntime.Operation
			send(http.MethodGet, operations+successID, "admin", nil, 200, &operation)
			return interruptedAgain.Load() && operation.Status == "uncertain" && operation.Receipt != nil &&
				operation.Receipt.State == "lnmp_provision_bundle" && operation.ClaimUntil != nil && !time.Now().Before(*operation.ClaimUntil)
		})
		stopRetry()
		approveContinuation()
		resumed.Store(true)
		watchLocalRuntimeFixture(t, server, config, os.Stderr)
	}
	waitForProvisionFixture(t, "lost provisioning receipt", lostReceipt.Load)
	if resume {
		current, err := os.Stat(databaseDir)
		if err != nil || !os.SameFile(originalDatabase, current) {
			t.Fatalf("approved continuation replaced the initialized database: %v", err)
		}
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id=$1`, successID); err != nil {
		t.Fatal(err)
	}
	var operation localruntime.Operation
	awaitLiveConnectorWorkflow(t, "read-only provisioning reconciliation", func() bool {
		send(http.MethodGet, operations+successID, "admin", nil, 200, &operation)
		return operation.Status == "succeeded" && operation.Receipt != nil && operation.Receipt.State == "active" && operation.Receipt.NativeLNMPProvision != nil
	})
	if authorizationCalls.Load() < 4 {
		t.Fatalf("expected separate authorization for the durable operation, database, bundle and release, saw %d", authorizationCalls.Load())
	}
	proof := operation.Receipt.NativeLNMPProvision
	if !proof.Release.ObservationOnly || !before.AcceptsEvidence(successID, *proof) || before.AcceptsEvidence("wrong-operation", *proof) {
		t.Fatal("receipt was not bound to an observed release and the correct operation")
	}
	observed, err := delivery.ObserveNativeLNMPProvision(t.Context(), profile, successID, before)
	if err != nil || observed.Database == nil || observed.Release == nil || *observed.Database != proof.Database || *observed.Release != proof.Release {
		t.Fatalf("independent provisioning reconciliation: %v", err)
	}
}

func waitForProvisionFixture(t *testing.T, phase string, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Minute)
	defer deadline.Stop()
	poll := time.NewTicker(500 * time.Millisecond)
	defer poll.Stop()
	for !ready() {
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", phase)
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-poll.C:
		}
	}
}
