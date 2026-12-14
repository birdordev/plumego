//go:build linux || darwin

package apitest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceSiteQuarantineApproval(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	diagnosticExec(t, db, "UPDATE cmp_memberships SET role='operator' WHERE principal_id='viewer'")
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}

	const id = "approved-quarantine"
	const operations = editConnector + "/operations"
	const operation = operations + "/" + id
	var lostReceipt atomic.Bool
	var authorizations atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == operation+"/authorize" {
			authorizations.Add(1)
		}
		if r.Method == http.MethodPut && r.URL.Path == operation+"/receipt" && lostReceipt.CompareAndSwap(false, true) {
			http.Error(w, "injected receipt transport failure", http.StatusServiceUnavailable)
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	send := func(method, path, actor string, value any, status int, out any) {
		t.Helper()
		var body string
		if value != nil {
			body = workspaceJSON(t, value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}

	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	site, vault, journal := filepath.Join(root, "site"), filepath.Join(root, "vault"), filepath.Join(root, "journal")
	for _, dir := range []string{site, filepath.Join(site, "public"), vault, journal} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile := func(path string, content []byte) {
		t.Helper()
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	profile, integrity := filepath.Join(root, "approval.json"), filepath.Join(root, "integrity.json")
	writeFile(integrity, []byte(workspaceJSON(t, delivery.IntegrityProfile{Root: site,
		Baseline: filepath.Join(root, "baseline.json"), Directories: []string{"public"}})))
	writeFile(profile, []byte(workspaceJSON(t, delivery.SiteQuarantineApprovalProfile{Name: "website",
		Version: "v1", Tenant: "tenant", Project: "project", Connector: "site", IntegrityProfile: integrity, Vault: vault})))
	tokenFile, config := filepath.Join(root, "token"), filepath.Join(root, "agent.json")
	writeFile(tokenFile, []byte(tokens["agent"]))
	writeFile(config, []byte(workspaceJSON(t, map[string]any{"token_file": tokenFile, "site_quarantine_profiles": []string{profile},
		"operation_workers": 1, "operation_journal": journal})))
	const path = "public/review.txt"
	content := []byte("approved evidence fixture")
	source := filepath.Join(site, path)
	writeFile(source, content)
	hash := sha256.Sum256(content)
	digest := hex.EncodeToString(hash[:])
	plan, err := localruntime.PlanIntegrityQuarantine(t.Context(), profile, id, path, digest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(workspaceJSON(t, plan), root) {
		t.Fatal("absolute site or vault path leaked into the approval")
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("POST", operations, "viewer", plan, 403, nil)
	tampered := plan
	tampered.ID = "different-id"
	send("POST", operations, "admin", tampered, 400, nil)
	tampered = plan
	tampered.Plan.Resource = "public/unapproved.txt"
	send("POST", operations, "admin", tampered, 400, nil)
	send("POST", strings.TrimSuffix(editConnector, "/site")+"/elsewhere/operations", "admin", plan, 400, nil)
	send("POST", strings.Replace(operations, "/projects/project/", "/projects/other/", 1), "admin", plan, 400, nil)
	send("POST", operations, "admin", plan, 201, nil)
	review := localruntime.OperationReview{SHA256: plan.Plan.SHA256, Action: "approve"}
	send("PUT", operation+"/review", "admin", review, 403, nil)
	send("PUT", operation+"/review", "reviewer", review, 200, nil)
	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim", "agent", nil, 200, &work)
	if work.Mode != "idle" {
		t.Fatal("approved quarantine bypassed target lease")
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("approval modified a live file before execution: %v", err)
	}
	watchWorkspaceEditFixture(t, server, config)
	awaitLiveConnectorWorkflow(t, "quarantine receipt failure", lostReceipt.Load)
	onSite, err := delivery.ReadSiteQuarantine(t.Context(), integrity, vault, id)
	if err != nil || onSite.State != "isolated" || onSite.SHA256 != digest || authorizations.Load() != 2 {
		t.Fatalf("site result after lost receipt: %+v, authorizations=%d, %v", onSite, authorizations.Load(), err)
	}
	if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file still resides in the release path: %v", err)
	}
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE (tenant_id,project_id,connector_id,operation_id)=('tenant','project','site',$1)`, id)
	var result localruntime.Operation
	awaitLiveConnectorWorkflow(t, "quarantine read-only reconciliation", func() bool {
		send("GET", operation, "admin", nil, 200, &result)
		return result.Status == "succeeded"
	})
	if result.Receipt == nil || result.Receipt.State != "isolated" || result.WriteAuthorizedAt == nil ||
		result.Plan != plan.Plan || authorizations.Load() != 2 {
		t.Fatalf("lost receipt was retried as a write: %+v, authorizations=%d", result, authorizations.Load())
	}
}
