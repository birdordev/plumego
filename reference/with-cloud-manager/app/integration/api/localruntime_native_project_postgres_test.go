package apitest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceNativeProjectDetails(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	if _, err := db.ExecContext(t.Context(),
		"INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','agent-other','service','test','agent-other');"+
			"INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('tenant','project','agent-other','viewer');"+
			"INSERT INTO cmp_project_service_accounts(tenant_id,project_id,principal_id) VALUES ('tenant','project','agent-other')"); err != nil {
		t.Fatal(err)
	}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := func(method, path, principal string, input any, status int, out any) {
		t.Helper()
		raw := ""
		if input != nil {
			raw = workspaceJSON(t, input)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	base := strings.TrimSuffix(editConnector, "/site")
	send(http.MethodPost, base, "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send(http.MethodPost, base, "admin", localruntime.Registration{ID: "other", Agent: "agent-other"}, 201, nil)
	hash := strings.Repeat("a", 64)
	observed := &delivery.ProjectObservation{Name: "billing", State: "running", CurrentVersion: "v1",
		Versions: []delivery.ProjectReleaseVersion{
			{Version: "v1", Runtime: "nodejs", FragmentSHA256: hash},
			{Version: "v2", Runtime: "nodejs", FragmentSHA256: strings.Repeat("b", 64)},
		}}
	resources := []localruntime.Resource{{ID: "native-project/billing", Name: "billing", Kind: "native-project", State: "running", Project: observed}}
	report := localruntime.Report{Sequence: 1, Resources: &resources}
	observed.CurrentVersion = "unregistered"
	send(http.MethodPut, editConnector+"/observation", "agent", report, 400, nil)
	observed.CurrentVersion = "v1"
	send(http.MethodPut, editConnector+"/observation", "agent", report, 200, nil)

	seed := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	seed("INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,approver,status,created_at,receipt) "+
		"SELECT 'tenant','project','site','deploy-'||lpad(i::text,2,'0'), "+
		"jsonb_build_object('kind','site-project-release','target','billing','version','v2','action','deploy','sha256',$1::text,'artifact_sha256',$1::text), "+
		"'admin','reviewer','succeeded',TIMESTAMPTZ '2026-01-01 00:00:00+00'+(52-i)*interval '1 minute', "+
		"jsonb_build_object('sha256',$1::text,'status','succeeded','state','running') FROM generate_series(1,52) AS i", hash)
	seed("INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,status) VALUES " +
		"('tenant','project','site','historic',jsonb_build_object('kind','site-project-release','target','historic','version','v1','action','backup-data'),'admin','requested')," +
		"('tenant','project','other','separate',jsonb_build_object('kind','site-project-release','target','billing','version','v9','action','backup-data'),'admin','requested')," +
		"('tenant','project','site','unrelated',jsonb_build_object('kind','compose','target','billing','version','v9'),'admin','requested')")

	target := editConnector + "/native-projects"
	var page localruntime.NativeProjectPage
	send(http.MethodGet, target, "viewer", nil, 200, &page)
	if len(page.Items) != 2 || page.Items[0].Name != "billing" || page.Items[1].Name != "historic" ||
		page.Items[1].Observation != nil || page.ObservedAt == nil {
		t.Fatalf("project inventory omitted observation or history: %+v", page)
	}
	var detail localruntime.NativeProjectDetail
	send(http.MethodGet, target+"/billing", "viewer", nil, 200, &detail)
	if p := detail.Protection; p.Connector != "site" || p.Backup != nil || p.Restore != nil || p.AlertID != nil {
		t.Fatalf("其他连接器或项目的备份出现在当前项目 %+v", p)
	}
	var historic localruntime.NativeProjectDetail
	send(http.MethodGet, target+"/historic", "viewer", nil, 200, &historic)
	if b := historic.Protection.Backup; b == nil || b.ID != "historic" || b.Status != "requested" {
		t.Fatalf("缺少待审批的备份 %+v", b)
	}
	if detail.Observation == nil || detail.Observation.CurrentVersion != "v1" || len(detail.Releases.Items) != 50 ||
		detail.Releases.Items[0].ID != "deploy-01" || detail.Releases.Items[0].Plan.Version != "v2" ||
		detail.Releases.Items[0].Approver != "reviewer" || detail.Releases.Items[0].Receipt == nil ||
		detail.Releases.Items[0].Receipt.State != "running" || detail.Releases.Next != "deploy-50" {
		t.Fatalf("detail confused observed version with history: %+v", detail.NativeProjectSummary)
	}
	cursor := detail.Releases.Next
	detail = localruntime.NativeProjectDetail{}
	send(http.MethodGet, target+"/billing?before="+cursor, "viewer", nil, 200, &detail)
	if len(detail.Releases.Items) != 2 || detail.Releases.Items[0].ID != "deploy-51" || detail.Releases.Items[1].ID != "deploy-52" || detail.Releases.Next != "" {
		t.Fatalf("history cursor skipped or repeated releases: %+v", detail.Releases)
	}
	send(http.MethodGet, target+"/billing?before=separate", "viewer", nil, 400, nil)
	send(http.MethodGet, target+"/billing?before=unrelated", "viewer", nil, 400, nil)
	send(http.MethodGet, target+"/missing", "viewer", nil, 404, nil)
	send(http.MethodGet, strings.Replace(target, "/tenants/tenant/", "/tenants/other/", 1)+"/billing", "viewer", nil, 403, nil)
	send(http.MethodGet, target+"?project=other", "viewer", nil, 400, nil)
	send(http.MethodGet, target+"/billing?before=deploy-01&before=deploy-02", "viewer", nil, 400, nil)

	// 同一站点的项目名称跨页排序，观测与发布记录中的同名项目只占一项。
	seed("INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,status) " +
		"SELECT 'tenant','project','site','other-'||lpad(i::text,2,'0'), " +
		"jsonb_build_object('kind','site-project-release','target','project-'||lpad(i::text,2,'0'),'version','v1'), " +
		"'admin','requested' FROM generate_series(1,50) AS i")
	page = localruntime.NativeProjectPage{}
	send(http.MethodGet, target, "viewer", nil, 200, &page)
	if len(page.Items) != 50 || page.Next != "project-48" {
		t.Fatalf("project inventory cursor: %d %q", len(page.Items), page.Next)
	}
	page = localruntime.NativeProjectPage{}
	send(http.MethodGet, target+"?after=project-48", "viewer", nil, 200, &page)
	if len(page.Items) != 2 || page.Next != "" || page.Items[1].Name != "project-50" {
		t.Fatalf("project inventory second page: %+v", page)
	}

	resources = []localruntime.Resource{}
	report.Sequence = 2
	send(http.MethodPut, editConnector+"/observation", "agent", report, 200, nil)
	seedLifecycle := func(connector, id, action, state string) {
		t.Helper()
		seed(`INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,approver,status,receipt)
			VALUES ('tenant','project',$1,$2,jsonb_build_object('kind','site-project-release','target','billing','version','v2','action',$3::text),
			'admin','reviewer','succeeded',jsonb_build_object('status','succeeded','state',$4::text))`, connector, id, action, state)
	}
	assertLifecycle := func(query, want string) {
		t.Helper()
		var response struct {
			Observation    *delivery.ProjectObservation `json:"observation"`
			LifecycleState string                       `json:"lifecycle_state"`
		}
		send(http.MethodGet, target+"/billing"+query, "viewer", nil, 200, &response)
		if response.Observation != nil || response.LifecycleState != want {
			t.Fatalf("project lifecycle at %q: got %q, want %q", query, response.LifecycleState, want)
		}
	}
	seedLifecycle("site", "retired", "retire", "retired")
	seedLifecycle("site", "registry-reclaimed", "reclaim", "reclaimed")
	assertLifecycle("?before=deploy-50", "reclaimed")
	seedLifecycle("site", "data-reclaimed", "reclaim-data", "data_reclaimed")
	seedLifecycle("site", "later-backup", "backup-data", "data_backed_up")
	seedLifecycle("other", "separate-registration", "register", "registered")
	assertLifecycle("", "data_reclaimed")
	assertLifecycle("?before=deploy-50", "data_reclaimed")
	seedLifecycle("site", "new-registration", "register", "registered")
	assertLifecycle("?before=deploy-50", "")
}
