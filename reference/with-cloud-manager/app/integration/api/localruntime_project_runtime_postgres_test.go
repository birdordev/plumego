package apitest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func TestAcceptanceProjectRuntimeApprovalAndLostReceipt(t *testing.T) {
	archive := os.Getenv("CMP_TEST_RUNTIME_NODE_ARCHIVE")
	version := os.Getenv("CMP_TEST_RUNTIME_NODE_VERSION")
	archiveSHA := os.Getenv("CMP_TEST_RUNTIME_NODE_SHA256")
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || archive == "" || version == "" || archiveSHA == "" {
		t.Skip("requires a disposable Linux host and a verified Node.js archive")
	}
	t.Run("import", func(t *testing.T) { testProjectRuntimeApprovalAndLostReceipt(t, archive, version, archiveSHA, false) })
	t.Run("console", func(t *testing.T) { testProjectRuntimeApprovalAndLostReceipt(t, archive, version, archiveSHA, true) })
}

func testProjectRuntimeApprovalAndLostReceipt(t *testing.T, archive, version, archiveSHA string, web bool) {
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
	operations := editConnector + "/operations"
	firstID, secondID := "runtime", "interrupted"
	if web {
		firstID, secondID = "00000000-0000-4000-8000-000000000071", "00000000-0000-4000-8000-000000000072"
	}
	op := operations + "/" + firstID
	interrupted := operations + "/" + secondID
	claims := editConnector + "/operation-claim"
	dropped := make(chan struct{})
	recorded := make(chan struct{}, 1)
	notPublished := make(chan struct{}, 1)
	var receipts, authorized atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case op + "/authorize":
			authorized.Add(1)
		case op + "/receipt":
			if receipts.Add(1) == 1 {
				http.Error(w, "response unavailable", http.StatusServiceUnavailable)
				close(dropped)
				return
			}
			defer func() {
				select {
				case recorded <- struct{}{}:
				default:
				}
			}()
		case interrupted + "/receipt":
			defer func() {
				select {
				case notPublished <- struct{}{}:
				default:
				}
			}()
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	send := func(method, path, principal string, body any, status int, out any) {
		t.Helper()
		raw := ""
		if body != nil {
			raw = workspaceJSON(t, body)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, principal, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", map[string]string{"id": "site", "agent": "agent"}, 201, nil)
	profile, config, artifact := projectRuntimeLiveFixture(t, tokens["agent"], archive, version, archiveSHA, web)
	plan, err := localruntime.PlanNativeProjectRuntime(t.Context(), profile)
	if err != nil {
		t.Fatal(err)
	}
	altered := plan
	altered.Manifest = strings.Replace(altered.Manifest, "/bin/node", "/bin/other", 1)
	send(http.MethodPost, operations, "admin", localruntime.OperationInput{ID: "modified", Plan: altered}, 400, nil)
	send(http.MethodPost, operations, "viewer", localruntime.OperationInput{ID: "viewer", Plan: plan}, 403, nil)
	submit := func(id, baseline string) localruntime.OperationPlan {
		t.Helper()
		if web {
			stop := watchWorkspaceEditFixture(t, server, config)
			defer stop()
			return submitRuntimePreflight(t, send, id, baseline)
		}
		send(http.MethodPost, operations, "admin", localruntime.OperationInput{ID: id, Plan: plan}, 201, nil)
		return plan
	}
	first := submit(firstID, "absent")
	var pending localruntime.OperationWork
	send(http.MethodPost, claims+"?mode=target", "agent", nil, 200, &pending)
	if pending.Mode != "idle" {
		t.Fatalf("worker claimed an unapproved plan: %s", pending.Mode)
	}
	review := localruntime.OperationReview{SHA256: first.SHA256, Action: "approve"}
	send(http.MethodPut, op+"/review", "admin", review, 403, nil)
	if web {
		send(http.MethodPost, editConnector+"/project-runtime-preflight-claim", "agent", map[string]any{}, 200, nil)
		send(http.MethodPut, op+"/review", "reviewer", review, 409, nil)
		send(http.MethodPost, editConnector+"/project-runtime-preflight-claim", "agent", runtimeTargetsForPlan(t, first), 200, nil)
	}
	send(http.MethodPut, op+"/review", "reviewer", review, 200, nil)
	var legacy localruntime.OperationWork
	send(http.MethodPost, claims, "agent", nil, 200, &legacy)
	if legacy.Mode != "idle" {
		t.Fatalf("lease-free worker claimed the runtime install: %s", legacy.Mode)
	}

	stop := watchWorkspaceEditFixture(t, server, config)
	awaitRuntimeSignal(t, dropped)
	stop()
	var unfinished localruntime.Operation
	send(http.MethodGet, op, "admin", nil, 200, &unfinished)
	if unfinished.Status != "claimed" || unfinished.Receipt != nil || unfinished.WriteAuthorizedAt == nil {
		t.Fatal("operation did not retain the authorized execution after losing its receipt")
	}
	dir := filepath.Join(filepath.Dir(profile), "runtimes", "nodejs", version)
	if got, err := exec.CommandContext(t.Context(), filepath.Join(dir, "runtime", "bin", "node"), "--version").Output(); err != nil || strings.TrimSpace(string(got)) != "v"+version {
		t.Fatalf("published Node.js does not run: %q %v", got, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "receipt.json"))
	if err != nil {
		t.Fatal(err)
	}
	// 撤走测试制品并使租约到期，接管者只能读回现场。
	if err := os.Remove(artifact); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second' WHERE operation_id=$1", firstID); err != nil {
		t.Fatal(err)
	}
	stopObserver := watchWorkspaceEditFixture(t, server, config)
	awaitRuntimeSignal(t, recorded)
	stopObserver()
	var completed localruntime.Operation
	send(http.MethodGet, op, "viewer", nil, 200, &completed)
	var installed delivery.ProjectRuntimeInstallReceipt
	if err := delivery.DecodeFile(filepath.Join(dir, "receipt.json"), &installed); err != nil {
		t.Fatal(err)
	}
	evidence := localruntime.ProjectRuntimeEvidence{RuntimeSHA256: installed.RuntimeSHA256, TreeSHA256: installed.TreeSHA256}
	if completed.Status != "succeeded" || completed.Receipt == nil || completed.Receipt.State != "installed" ||
		completed.Receipt.Runtime == nil || *completed.Receipt.Runtime != evidence || authorized.Load() != 1 {
		t.Fatalf("readback did not settle the original install: %+v, authorize calls %d", completed.Receipt, authorized.Load())
	}
	if current, err := os.ReadFile(filepath.Join(dir, "receipt.json")); err != nil || string(current) != string(raw) {
		t.Fatalf("readback changed the site receipt: %v", err)
	}

	second := submit(secondID, "installed")
	review.SHA256 = second.SHA256
	send(http.MethodPut, interrupted+"/review", "reviewer", review, 200, nil)
	var claim localruntime.OperationWork
	send(http.MethodPost, claims+"?mode=target", "agent", nil, 200, &claim)
	if claim.Mode != "execute" || claim.Operation == nil || claim.Operation.ID != secondID || claim.Lease == "" {
		t.Fatalf("did not claim interrupted attempt: %s", claim.Mode)
	}
	if web {
		send(http.MethodPost, editConnector+"/project-runtime-preflight-claim", "agent", map[string]any{}, 200, nil)
		send(http.MethodPost, interrupted+"/authorize", "agent", map[string]string{
			"sha256": second.SHA256, "lease": claim.Lease,
		}, 409, nil)
	}
	send(http.MethodPut, interrupted+"/receipt", "agent", map[string]any{
		"sha256": second.SHA256, "status": "succeeded", "state": "installed", "lease": claim.Lease, "runtime": evidence,
	}, 409, nil)
	if _, err := db.ExecContext(t.Context(), "UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second' WHERE operation_id=$1", secondID); err != nil {
		t.Fatal(err)
	}
	stopUnsent := watchWorkspaceEditFixture(t, server, config)
	awaitRuntimeSignal(t, notPublished)
	stopUnsent()
	var rejected localruntime.Operation
	send(http.MethodGet, interrupted, "admin", nil, 200, &rejected)
	if rejected.Status != "rejected" || rejected.WriteAuthorizedAt != nil || rejected.Receipt == nil ||
		rejected.Receipt.State != "runtime_install_not_dispatched" || rejected.Receipt.Runtime != nil {
		t.Fatalf("preauthorization crash did not settle without publication: %+v", rejected.Receipt)
	}
}

func runtimeTargetsForPlan(t *testing.T, plan localruntime.OperationPlan) map[string]any {
	t.Helper()
	var preview delivery.ProjectRuntimeInstallPreview
	if err := json.Unmarshal([]byte(plan.Manifest), &preview); err != nil {
		t.Fatal(err)
	}
	key := composeFixtureDigest("native-project-runtime\x00" + plan.Target + "\x00" + plan.Version)
	return map[string]any{key: struct {
		delivery.ProjectRuntimeInstallPlan
		Generation string `json:"generation"`
	}{preview.Intent, plan.Generation}}
}

func submitRuntimePreflight(t *testing.T, send func(string, string, string, any, int, any), id, baseline string) localruntime.OperationPlan {
	t.Helper()
	const catalog = editConnector + "/project-runtime-targets"
	const preflights = editConnector + "/project-runtime-preflights"
	type runtimeTarget struct {
		Generation string `json:"generation"`
	}
	send(http.MethodGet, catalog, "viewer", nil, 403, nil)
	var targets map[string]runtimeTarget
	var state localruntime.ConnectorPreflightState
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	wait := func() {
		t.Helper()
		select {
		case <-ctx.Done():
			t.Fatal("runtime catalog or preflight did not become ready")
		case <-ticker.C:
		}
	}
	for len(targets) == 0 {
		send(http.MethodGet, catalog, "admin", nil, 200, &targets)
		if len(targets) == 0 {
			wait()
		}
	}
	if len(targets) != 1 {
		t.Fatalf("unexpected project runtime targets: %v", targets)
	}
	for key, target := range targets {
		send(http.MethodPost, preflights, "admin", map[string]string{
			"id": id, "profile": key, "generation": target.Generation,
		}, 201, &state)
	}
	item := preflights + "/" + id
	for state.Status == "pending" || state.Status == "claimed" {
		wait()
		send(http.MethodGet, item, "admin", nil, 200, &state)
	}
	if state.Plan == nil || state.Status != "ready" {
		t.Fatalf("runtime preflight did not produce a plan: %s", state.Status)
	}
	var preview delivery.ProjectRuntimeInstallPreview
	if err := json.Unmarshal([]byte(state.Plan.Manifest), &preview); err != nil || preview.PreviousState != baseline {
		t.Fatalf("incorrect site baseline: %s %v", preview.PreviousState, err)
	}
	send(http.MethodPost, editConnector+"/operations", "admin", localruntime.OperationInput{ID: id, Plan: *state.Plan}, 400, nil)
	send(http.MethodPost, item+"/submit", "admin", map[string]string{"sha256": state.Plan.SHA256}, 201, nil)
	return *state.Plan
}

func projectRuntimeLiveFixture(t *testing.T, token, archive, version, checksum string, web bool) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	root, journal := filepath.Join(dir, "runtimes"), filepath.Join(dir, "journal")
	for _, path := range []string{root, journal} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	host, err := delivery.ServiceHostIdentity()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(dir, filepath.Base(archive))
	copyFile, err := os.OpenFile(artifact, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(errors.Join(err, source.Close()))
	}
	_, err = io.Copy(copyFile, io.LimitReader(source, 1<<30+1))
	if err := errors.Join(err, source.Close(), copyFile.Close()); err != nil {
		t.Fatal(err)
	}
	tokenFile, profile, config := filepath.Join(dir, "token"), filepath.Join(dir, "runtime.json"), filepath.Join(dir, "agent.json")
	files := map[string]string{
		tokenFile: token,
		profile: workspaceJSON(t, delivery.ProjectRuntimeInstallProfile{Kind: "nodejs", Version: version, Arch: runtime.GOARCH,
			HostSHA256: host, Root: root, Archive: artifact, ArchiveSHA: checksum, Prefix: strings.TrimSuffix(filepath.Base(archive), ".tar.gz"), Binary: "bin/node"}),
		config: workspaceJSON(t, map[string]any{"token_file": tokenFile, "operation_workers": 1,
			"operation_journal": journal, "project_runtime_profiles": []string{profile}, "project_runtime_console": web}),
	}
	for path, body := range files {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return profile, config, artifact
}

func awaitRuntimeSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatal(errors.Join(errors.New("runtime agent did not reach expected state"), ctx.Err()))
	}
}
