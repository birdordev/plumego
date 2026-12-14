//go:build linux || darwin

package apitest

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

type fixtureWorkspacePathGrant struct {
	Sources []string `json:"sources,omitempty"`
	Targets []string `json:"targets"`
}

func setWorkspaceFixturePaths(t *testing.T, configPath string, policy map[string]fixtureWorkspacePathGrant) {
	t.Helper()
	setWorkspaceFixtureActions(t, configPath, slices.Sorted(maps.Keys(policy))...)
	updateWorkspaceFixture(t, configPath, func(mount map[string]any) { mount["write_paths"] = policy })
}

func TestWorkspaceWritePathAuthorization(t *testing.T) {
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
	send := func(method, path, principal string, body any, status int, out any) {
		t.Helper()
		var text string
		if body != nil {
			text = workspaceJSON(t, body)
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(text))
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
	generation, hash := strings.Repeat("a", 64), strings.Repeat("b", 64)
	publish := func(actions []string, policy map[string]fixtureWorkspacePathGrant, status int) {
		t.Helper()
		send("POST", editWorkspace+"/claim", "agent", map[string]any{"items": []map[string]any{
			{"name": "website", "generation": generation, "write_actions": actions, "write_paths": policy},
		}}, status, nil)
	}
	publish([]string{"copy"}, map[string]fixtureWorkspacePathGrant{"copy": {Sources: []string{"../private"}, Targets: []string{"publish"}}}, 400)
	publish([]string{"copy"}, nil, 400)
	publish([]string{"copy", "archive"}, map[string]fixtureWorkspacePathGrant{"copy": {Sources: []string{"incoming"}, Targets: []string{"publish"}}}, 400)
	policy := map[string]fixtureWorkspacePathGrant{
		"copy":    {Sources: []string{"incoming"}, Targets: []string{"publish"}},
		"archive": {Sources: []string{"incoming"}, Targets: []string{"archives"}},
	}
	publish([]string{"copy", "archive"}, policy, 200)
	var catalog struct {
		Items []struct {
			WriteActions []string                             `json:"write_actions"`
			WritePaths   map[string]fixtureWorkspacePathGrant `json:"write_paths"`
		} `json:"items"`
	}
	send("GET", editWorkspace, "admin", nil, 200, &catalog)
	if len(catalog.Items) != 1 || !slices.Equal(catalog.Items[0].WriteActions, []string{"archive", "copy"}) ||
		!slices.Equal(catalog.Items[0].WritePaths["copy"].Targets, []string{"publish"}) {
		t.Fatalf("catalog omitted path grants: %+v", catalog)
	}
	var legacyProjection bool
	if err := db.QueryRowContext(t.Context(), `SELECT write_actions->'website'='[]'::jsonb
		AND NOT (copy_sources ? 'website') AND NOT (archive_sources ? 'website')
		FROM cmp_local_workspace_catalogs WHERE (tenant_id,project_id,connector_id)=('tenant','project','site')`).
		Scan(&legacyProjection); err != nil || !legacyProjection {
		t.Fatalf("the legacy policy did not deny path-scoped writes: %t %v", legacyProjection, err)
	}
	allowed := localruntime.WorkspaceCopyItem{ID: "78c38a68-4a34-4e73-a628-81ca26914301", Source: "incoming/first.txt", Target: "publish/first.txt", SHA256: hash}
	denied := localruntime.WorkspaceCopyItem{ID: "78c38a68-4a34-4e73-a628-81ca26914302", Source: "incoming/second.txt", Target: "publish-private/second.txt", SHA256: hash}
	batch := localruntime.WorkspaceCopyBatch{Workspace: "website", Generation: generation, Items: []localruntime.WorkspaceCopyItem{allowed, denied}}
	const operations = editConnector + "/operations/"
	send("POST", editWorkspace+"/copy", "admin", batch, 409, nil)
	send("GET", operations+allowed.ID, "admin", nil, 404, nil)

	archive := map[string]any{
		"id": "78c38a68-4a34-4e73-a628-81ca26914303", "workspace": "website", "generation": generation,
		"action": "archive", "target": "archives/result.zip",
		"files": []map[string]string{{"path": "incoming/first.txt", "sha256": hash}, {"path": "private/secret.txt", "sha256": hash}},
	}
	send("POST", editWorkspace+"/archive", "admin", archive, 409, nil)

	batch.Items = []localruntime.WorkspaceCopyItem{allowed}
	var submitted localruntime.OperationPage
	send("POST", editWorkspace+"/copy", "admin", batch, 201, &submitted)
	if len(submitted.Items) != 1 {
		t.Fatalf("authorized transfer yielded %+v", submitted)
	}
	op := submitted.Items[0]
	decision := localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256}
	policy["copy"] = fixtureWorkspacePathGrant{Sources: []string{"incoming"}, Targets: []string{"different"}}
	publish([]string{"copy", "archive"}, policy, 200)
	send("PUT", operations+op.ID+"/review", "reviewer", decision, 409, nil)
	policy["copy"] = fixtureWorkspacePathGrant{Sources: []string{"incoming"}, Targets: []string{"publish"}}
	publish([]string{"copy", "archive"}, policy, 200)
	publishMembers := func(writers, reviewers []string, readers ...string) {
		t.Helper()
		source := map[string]any{"name": "website", "generation": generation, "write_actions": []string{"copy", "archive"},
			"write_paths": policy, "writer_principals": writers, "reviewer_principals": reviewers}
		if readers != nil {
			source["reader_principals"] = readers
		}
		send("POST", editWorkspace+"/claim", "agent", map[string]any{"items": []map[string]any{source}}, 200, nil)
	}
	publishMembers([]string{"admin"}, []string{})
	send("PUT", operations+op.ID+"/review", "reviewer", decision, 403, nil)
	publishMembers([]string{}, []string{"reviewer"})
	send("POST", editWorkspace+"/copy", "admin", batch, 403, nil)
	send("PUT", operations+op.ID+"/review", "reviewer", decision, 403, nil)
	publishMembers([]string{"admin"}, []string{"reviewer"}, "viewer")
	send("POST", editWorkspace+"/copy", "admin", batch, 403, nil)
	send("PUT", operations+op.ID+"/review", "reviewer", decision, 403, nil)
	publishMembers([]string{"admin"}, []string{"reviewer"})
	send("PUT", operations+op.ID+"/review", "reviewer", decision, 200, nil)
	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", nil, 200, &work)
	if work.Operation == nil || work.Operation.ID != op.ID || work.Lease == "" {
		t.Fatalf("expected approved copy lease: %+v", work.Operation)
	}
	lease := map[string]string{"sha256": op.Plan.SHA256, "lease": work.Lease}
	publishMembers([]string{"admin"}, []string{})
	send("POST", operations+op.ID+"/authorize", "agent", lease, 403, nil)
	publishMembers([]string{}, []string{"reviewer"})
	send("POST", operations+op.ID+"/authorize", "agent", lease, 403, nil)
	policy["copy"] = fixtureWorkspacePathGrant{Sources: []string{"incoming/second.txt"}, Targets: []string{"publish"}}
	publish([]string{"copy", "archive"}, policy, 200)
	send("POST", operations+op.ID+"/authorize", "agent", map[string]string{"sha256": op.Plan.SHA256, "lease": work.Lease}, 409, nil)
	send("GET", operations+op.ID, "admin", nil, 200, &op)
	if op.WriteAuthorizedAt != nil {
		t.Fatal("the narrowed source scope did not block dispatch")
	}
}
