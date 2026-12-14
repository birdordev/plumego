//go:build linux || darwin

package apitest

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestWorkspaceOperationHistory(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	seedWorkspaceOperationHistory(t, db)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	type historyPage struct {
		Items []struct {
			ID           string `json:"id"`
			Source       string `json:"source"`
			Resource     string `json:"resource"`
			Status       string `json:"status"`
			ReceiptState string `json:"receipt_state"`
		} `json:"items"`
		Next string `json:"next"`
	}
	get := func(path, principal string, status int) historyPage {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("GET %s as %s returned %d want %d: %s", path, principal, w.Code, status, w.Body)
		}
		var page historyPage
		if status == http.StatusOK {
			testsupport.DecodeProjectData(t, w, &page)
			for _, field := range []string{`"manifest"`, `"artifact_sha256"`, `"requester"`} {
				if strings.Contains(w.Body.String(), field) {
					t.Fatalf("operation list returned private plan field %s", field)
				}
			}
		}
		return page
	}
	list := editWorkspace + "/operations"
	base := list + "?workspace=website"
	for _, role := range []string{"viewer", "reviewer", "agent"} {
		get(base, role, 403)
	}
	get(strings.Replace(base, "/projects/project/", "/projects/private/", 1), "admin", 403)
	get(strings.Replace(base, "/local-connectors/site/", "/local-connectors/missing/", 1), "admin", 404)
	for _, query := range []string{"", "?workspace=website&workspace=other", "?workspace=website&unknown=a",
		"?workspace=website&q=%00", "?workspace=website&q=%FF", "?workspace=website&action=deploy",
		"?workspace=website&status=not-a-state", "?workspace=website&after=bad", "?workspace=website&q="} {
		get(list+query, "admin", 400)
	}
	filter := base + "&action=move&status=requested&q=" + url.QueryEscape("dir/100%_")
	page := get(filter, "admin", 200)
	if len(page.Items) != 50 || page.Items[0].ID != "move-52" || page.Items[49].ID != "move-03" ||
		page.Items[0].Source != "dir/100%_origin.htm" || page.Next == "" {
		t.Fatalf("invalid filtered first page: %+v", page)
	}
	next := "&after=" + url.QueryEscape(page.Next)
	page = get(filter+next, "admin", 200)
	if len(page.Items) != 2 || page.Items[0].ID != "move-02" || page.Items[1].ID != "move-01" || page.Next != "" {
		t.Fatalf("invalid filtered continuation: %+v", page)
	}
	get(base+next, "admin", 400)
	get(strings.Replace(filter, "workspace=website", "workspace=separate", 1)+next, "admin", 400)
	get(strings.Replace(filter, "/local-connectors/site/", "/local-connectors/other/", 1)+next, "admin", 400)
	page = get(base+"&action=archive&status=succeeded&q="+url.QueryEscape("报告"), "admin", 200)
	if len(page.Items) != 1 || page.Items[0].ID != "archive-01" || page.Items[0].Resource != "release.zip" ||
		page.Items[0].ReceiptState != "archived" {
		t.Fatalf("archive member search or receipt missing: %+v", page)
	}
	page = get(base+"&q=move-45", "admin", 200)
	if len(page.Items) != 1 || page.Items[0].ID != "move-45" {
		t.Fatalf("operation ID search returned %+v", page)
	}
	response := httptest.NewRecorder()
	app.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, editConnector+"/operations/move-45", nil))
	if response.Code != 401 {
		t.Fatalf("operation detail accepted an unauthenticated request: %d", response.Code)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, editConnector+"/operations/move-45", nil)
	req.Header.Set("Authorization", "Bearer "+tokens["admin"])
	response = httptest.NewRecorder()
	app.ServeHTTP(response, req)
	var detail localruntime.Operation
	if response.Code != 200 {
		t.Fatalf("operation detail returned %d: %s", response.Code, response.Body)
	}
	testsupport.DecodeProjectData(t, response, &detail)
	if detail.ID != "move-45" || detail.Plan.Source != "dir/100%_origin.htm" || detail.Plan.Resource != "dir/file-45.html" {
		t.Fatalf("operation summary did not link to the original plan: %+v", detail)
	}
}

func seedWorkspaceOperationHistory(t *testing.T, db *sql.DB) {
	t.Helper()
	diagnosticExec(t, db, `INSERT INTO cmp_projects VALUES ('tenant','private');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','private-agent','service','test','private-agent');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','private','private-agent','viewer');
		INSERT INTO cmp_project_service_accounts (tenant_id,project_id,principal_id)
		VALUES ('tenant','project','viewer'),('tenant','private','private-agent');
		INSERT INTO cmp_local_connectors (tenant_id,project_id,connector_id,agent_id)
		VALUES ('tenant','project','site','agent'),('tenant','project','other','viewer'),('tenant','private','site','private-agent');`)
	diagnosticExec(t, db, `INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,status,created_at)
		SELECT 'tenant','project','site','move-'||lpad(i::text,2,'0'),
			jsonb_build_object('kind','workspace-move','target','website','action','move',
				'source','dir/100%_origin.htm','resource','dir/file-'||lpad(i::text,2,'0')||'.html',
				'sha256',repeat('a',64),'artifact_sha256',repeat('b',64),'generation',repeat('c',64)),
			'admin','requested',timestamptz '2026-01-02 00:00:00+00'
		FROM generate_series(1,52) AS i`)
	diagnosticExec(t, db, `INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,status,receipt)
		VALUES
		('tenant','project','other','move-separate', '{"kind":"workspace-move","target":"website","action":"move","resource":"dir/100%_elsewhere.html"}', 'admin','requested',NULL),
		('tenant','private','site','move-private', '{"kind":"workspace-move","target":"website","action":"move","resource":"dir/100%_private.html"}', 'admin','requested',NULL),
		('tenant','project','site','move-different', '{"kind":"workspace-move","target":"separate","action":"move","resource":"dir/100%_different.html"}', 'admin','requested',NULL),
		('tenant','project','site','move-wildcard-decoy', '{"kind":"workspace-move","target":"website","action":"move","resource":"dir/100abwildcard.html"}', 'admin','requested',NULL),
		('tenant','project','site','edit-other-status', '{"kind":"workspace-move","target":"website","action":"move","resource":"dir/100%_approved.html"}', 'admin','approved',NULL),
		('tenant','project','site','unrelated', '{"kind":"compose","target":"website","action":"move","resource":"dir/100%_unrelated.html"}', 'admin','requested',NULL),
		('tenant','project','site','archive-01', jsonb_build_object('kind','workspace-archive','target','website','action','archive',
			'resource','release.zip','manifest','[{"path":"docs/报告.txt","sha256":"recorded-digest"}]'), 'admin','succeeded','{"state":"archived"}'),
		('tenant','project','site','archive-02', '{"kind":"workspace-archive","target":"website","action":"archive","resource":"old.zip","manifest":"invalid-json"}', 'admin','succeeded',NULL)`)
}
