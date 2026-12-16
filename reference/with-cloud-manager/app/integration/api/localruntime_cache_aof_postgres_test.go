package apitest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceLocalCacheAOFRecovery(t *testing.T) {
	profile := os.Getenv("PLUMEGO_API_AOF_RESTORE")
	if profile == "" {
		t.Skip("set a disposable cache AOF profile for the running agent")
	}
	verifyCacheAOFRecoveryAPI(t, profile)
}

func verifyCacheAOFRecoveryAPI(t *testing.T, profile string) {
	t.Helper()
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
	server := httptest.NewServer(app)
	t.Cleanup(server.Close)
	send := func(method, path, actor string, value any, status int, out any) {
		t.Helper()
		raw := ""
		if value != nil {
			raw = workspaceJSON(t, value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s with %s: got %d want %d: %s", method, path, actor, response.Code, status, response.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, response, out)
		}
	}
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	plan, err := localruntime.PlanCacheAOFRestore(t.Context(), profile)
	if err != nil {
		t.Fatal(err)
	}
	command := localruntime.OperationInput{ID: "cache-aof", Plan: plan}
	list := editConnector + "/operations"
	item := list + "/" + command.ID
	claim := editConnector + "/operation-claim"
	send(http.MethodPost, list, "viewer", command, 403, nil)
	send(http.MethodPost, list, "admin", command, 201, nil)
	var work localruntime.OperationWork
	send(http.MethodPost, claim+"?mode=target", "agent", nil, 200, &work)
	if work.Mode != "idle" {
		t.Fatal("unapproved AOF recovery was claimed")
	}
	review := localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"}
	send(http.MethodPut, item+"/review", "admin", review, 403, nil)
	send(http.MethodPut, item+"/review", "reviewer", review, 200, nil)
	send(http.MethodPost, claim, "agent", nil, 200, &work)
	if work.Mode != "idle" {
		t.Fatal("worker without a target lease claimed AOF recovery")
	}

	private := t.TempDir()
	tokenFile := filepath.Join(private, "token")
	journal := filepath.Join(private, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokenFile, []byte(tokens["agent"]), 0600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(private, "collector.json")
	body := workspaceJSON(t, map[string]any{"token_file": tokenFile, "operation_journal": journal, "operation_workers": 1,
		"cache_aof_restore_profiles": []string{profile}})
	if err := os.WriteFile(config, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	var output bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- localruntime.Run(ctx, []string{"watch", "tenant", "project", "site", config}, server.URL, "", nil, &output, nil)
	}()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("cache AOF agent exited: %v (%s)", err, output.String())
		}
		if t.Failed() && output.Len() != 0 {
			t.Log(output.String())
		}
	}()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		var op localruntime.Operation
		send(http.MethodGet, item, "admin", nil, 200, &op)
		if op.Status == "succeeded" && op.Receipt != nil && op.Receipt.CacheAOFRestore != nil {
			evidence := op.Receipt.CacheAOFRestore
			if op.Approver == op.Requester || op.WriteAuthorizedAt == nil || op.RunUntil == nil || evidence.PlanSHA256 != plan.SHA256 ||
				evidence.ManifestSHA256 != plan.ArtifactSHA256 || evidence.VerifiedShards != 3 || evidence.VerifiedSlots != 16384 || !evidence.ObjectivesMet {
				t.Fatalf("unexpected persisted evidence: %+v", op)
			}
			t.Logf("verified %d shards, %d slots, RPO %d ms, RTO %d ms", evidence.VerifiedShards, evidence.VerifiedSlots, evidence.ObservedRPOMS, evidence.ObservedRTOMS)
			assertRecoveryLedgerMeasurement(t, func(path string, out any) {
				send(http.MethodGet, path, "viewer", nil, 200, out)
			}, op.Plan.Kind, op.ID, op.Status, evidence.ObservedRPOMS, evidence.ObservedRTOMS, evidence.ReadBackAt, evidence.ObjectivesMet)
			return
		}
		if op.Status != "approved" && op.Status != "claimed" {
			t.Fatalf("restore did not succeed: %q %+v", op.Status, op.Receipt)
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	t.Fatalf("waiting for cache AOF receipt: %v", ctx.Err())
}
