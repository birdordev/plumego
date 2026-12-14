//go:build linux || darwin

package apitest

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func awaitWorkspaceWritePolicy(t *testing.T, send func(string, string, string, string, int, any),
	explicit bool, action string, legacy func(localruntime.WorkspaceSource) bool,
) localruntime.WorkspaceSource {
	t.Helper()
	var catalog struct {
		Items []localruntime.WorkspaceSource
	}
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); {
		send("GET", editWorkspace, "admin", "", 200, &catalog)
		if len(catalog.Items) == 1 {
			site := catalog.Items[0]
			if explicit && site.WriteActions != nil && slices.Equal(*site.WriteActions, []string{action}) {
				return site
			}
			if !explicit && legacy(site) {
				return site
			}
		}
		time.Sleep(80 * time.Millisecond)
	}
	t.Fatalf("workspace did not advertise expected action %q: %+v", action, catalog.Items)
	return localruntime.WorkspaceSource{}
}

func TestWorkspaceWriteActionRevocation(t *testing.T) {
	t.Parallel()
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
	send := func(method, path, principal string, input any, status int, out any) {
		t.Helper()
		var body string
		if input != nil {
			body = workspaceJSON(t, input)
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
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
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	generation := strings.Repeat("a", 64)
	advertise := func(actions []string, status int) {
		t.Helper()
		send("POST", editWorkspace+"/claim", "agent", map[string]any{
			"items": []map[string]any{{"name": "website", "generation": generation, "write_actions": actions}},
		}, status, nil)
	}
	advertise([]string{"archive", "archive"}, 400)
	advertise([]string{"archive", "unknown"}, 400)
	advertise([]string{"edit"}, 400)
	send("POST", editWorkspace+"/claim", "agent", map[string]any{
		"items": []map[string]any{{"name": "website", "generation": generation, "write_actions": []string{}, "archive": true}},
	}, 400, nil)
	advertise([]string{"archive"}, 200)

	create := func(id, action, target string, status int) localruntime.Operation {
		t.Helper()
		var op localruntime.Operation
		var output any
		if status == 201 {
			output = &op
		}
		source := "html/index.html"
		if action == "extract" {
			source = "site.zip"
		}
		send("POST", editWorkspace+"/archive", "admin", map[string]any{
			"id": id, "workspace": "website", "generation": generation, "action": action, "target": target,
			"files": []map[string]string{{"path": source, "sha256": strings.Repeat("c", 64)}},
		}, status, output)
		return op
	}
	approved := create("c0af0aba-1fb6-48c9-a8cc-c20578301601", "archive", "first.zip", 201)
	requested := create("c0af0aba-1fb6-48c9-a8cc-c20578301602", "archive", "second.zip", 201)
	create("c0af0aba-1fb6-48c9-a8cc-c20578301603", "extract", "extract-dir", 409)
	review := func(op localruntime.Operation, status int) {
		t.Helper()
		send("PUT", editConnector+"/operations/"+op.ID+"/review", "reviewer", localruntime.OperationReview{
			Action: "approve", SHA256: op.Plan.SHA256,
		}, status, nil)
	}
	review(approved, 200)
	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", nil, 200, &work)
	if work.Operation == nil || work.Operation.ID != approved.ID || work.Lease == "" {
		t.Fatalf("did not obtain the expected archive lease: %+v", work.Operation)
	}
	advertise([]string{}, 200)
	review(requested, 409)
	var observed localruntime.Operation
	send("POST", editConnector+"/operations/"+approved.ID+"/authorize", "agent",
		map[string]string{"sha256": approved.Plan.SHA256, "lease": work.Lease}, 409, nil)
	send("GET", editConnector+"/operations/"+approved.ID, "admin", nil, 200, &observed)
	if observed.WriteAuthorizedAt != nil {
		t.Fatal("permission withdrawal did not prevent the write fence from opening")
	}
}
