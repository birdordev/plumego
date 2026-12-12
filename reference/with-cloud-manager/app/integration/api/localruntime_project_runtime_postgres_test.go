package apitest

import (
	"context"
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
	op := operations + "/runtime"
	interrupted := operations + "/interrupted"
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
	profile, config, artifact := projectRuntimeLiveFixture(t, tokens["agent"], archive, version, archiveSHA)
	plan, err := localruntime.PlanNativeProjectRuntime(t.Context(), profile)
	if err != nil {
		t.Fatal(err)
	}
	altered := plan
	altered.Manifest = strings.Replace(altered.Manifest, "/bin/node", "/bin/other", 1)
	send(http.MethodPost, operations, "admin", localruntime.OperationInput{ID: "modified", Plan: altered}, 400, nil)
	send(http.MethodPost, operations, "viewer", localruntime.OperationInput{ID: "viewer", Plan: plan}, 403, nil)
	send(http.MethodPost, operations, "admin", localruntime.OperationInput{ID: "runtime", Plan: plan}, 201, nil)
	var pending localruntime.OperationWork
	send(http.MethodPost, claims+"?mode=target", "agent", nil, 200, &pending)
	if pending.Mode != "idle" {
		t.Fatalf("worker claimed an unapproved plan: %s", pending.Mode)
	}
	review := localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"}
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
	if _, err := db.ExecContext(t.Context(), "UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second' WHERE operation_id='runtime'"); err != nil {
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

	send(http.MethodPost, operations, "admin", localruntime.OperationInput{ID: "interrupted", Plan: plan}, 201, nil)
	send(http.MethodPut, interrupted+"/review", "reviewer", review, 200, nil)
	var claim localruntime.OperationWork
	send(http.MethodPost, claims+"?mode=target", "agent", nil, 200, &claim)
	if claim.Mode != "execute" || claim.Operation == nil || claim.Operation.ID != "interrupted" || claim.Lease == "" {
		t.Fatalf("did not claim interrupted attempt: %s", claim.Mode)
	}
	send(http.MethodPut, interrupted+"/receipt", "agent", map[string]any{
		"sha256": plan.SHA256, "status": "succeeded", "state": "installed", "lease": claim.Lease, "runtime": evidence,
	}, 409, nil)
	if _, err := db.ExecContext(t.Context(), "UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second' WHERE operation_id='interrupted'"); err != nil {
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

func projectRuntimeLiveFixture(t *testing.T, token, archive, version, checksum string) (string, string, string) {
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
			"operation_journal": journal, "project_runtime_profiles": []string{profile}}),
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
