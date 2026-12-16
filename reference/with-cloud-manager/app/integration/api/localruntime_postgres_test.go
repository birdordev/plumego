package apitest

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceLocalConnector(t *testing.T) {
	t.Parallel()
	db, ctx := dbtest.Open(t), t.Context()
	if err := cloudapp.MigrateCloudManagerSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('tenant'),('foreign');
		INSERT INTO cmp_projects VALUES ('tenant','project'),('tenant','other'),('foreign','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
		 ('tenant','admin','service','test','admin'),('tenant','agent','service','test','agent'),('tenant','lease-agent','service','test','lease-agent'),
		 ('tenant','viewer','service','test','viewer'),('tenant','reviewer','service','test','reviewer'),('foreign','outsider','service','test','outsider');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
		 ('tenant','project','admin','admin'),('tenant','other','admin','admin'),
		 ('tenant','project','agent','viewer'),('tenant','project','lease-agent','viewer'),('tenant','project','viewer','viewer'),('tenant','project','reviewer','approver'),
		 ('foreign','project','outsider','admin');
		INSERT INTO cmp_project_service_accounts (tenant_id,project_id,principal_id)
		 VALUES ('tenant','project','agent'),('tenant','project','lease-agent')`)
	tokens := map[string]string{}
	for _, principal := range []string{"admin", "agent", "lease-agent", "viewer", "reviewer", "outsider"} {
		token := strings.Repeat("local-connector-test-", 2) + principal
		tokens[principal] = token
		hash := sha256.Sum256([]byte(token))
		tenant := "tenant"
		if principal == "outsider" {
			tenant = "foreign"
		}
		exec(`INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
			VALUES ($1,$2,$3,statement_timestamp()+interval '1 hour')`, hash[:], tenant, principal)
	}
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := func(method, path, actor, data string, status int, out any) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(data))
		if data != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if actor != "" {
			r.Header.Set("Authorization", "Bearer "+tokens[actor])
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s expected %d, got %d: %s", method, path, status, w.Code, w.Body.String())
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
		return w.Body.String()
	}
	send(http.MethodGet, "/readyz", "", "", 200, nil)
	const list = "/v1/tenants/tenant/projects/project/local-connectors"
	const target = list + "/mac"
	const observation = target + "/observation"
	const registration = `{"id":"mac","agent":"agent"}`
	send("POST", list, "viewer", registration, 403, nil)
	send("POST", list, "admin", registration, 201, nil)
	send("POST", list, "admin", `{"id":"malicious","agent":"agent"}`, 409, nil)
	send("GET", target, "outsider", "", 403, nil)

	var catalog localruntime.DeliveryCatalog
	send("GET", target+"/delivery-catalog", "viewer", "", 200, &catalog)
	if len(catalog.Templates) != 4 || catalog.Templates[3].Name != "lnmp" || catalog.Compose {
		t.Fatalf("unexpected site delivery catalog: %+v", catalog)
	}
	send("GET", target+"/delivery-catalog", "outsider", "", 403, nil)
	send("GET", "/v1/tenants/tenant/projects/other/local-connectors/mac/delivery-catalog", "admin", "", 404, nil)

	send("GET", "/v1/tenants/tenant/projects/other/local-connectors/mac", "admin", "", 404, nil)
	send("PUT", observation, "viewer", `{"sequence":1}`, 403, nil)
	send("PUT", observation, "agent", `{"sequence":1,"sequence":2}`, 400, nil)
	const report = `{"sequence":1,"resources":[{"id":"colima:dev","kind":"colima-profile","name":"dev","state":"running"}]}`
	first := send("PUT", observation, "agent", report, 200, nil)
	replay := send("PUT", observation, "agent", report, 200, nil)
	if first != replay {
		t.Fatalf("report replay changed receipt: %s != %s", first, replay)
	}
	send("PUT", observation, "agent", `{"sequence":1,"resources":[]}`, 409, nil)
	send("PUT", observation, "agent", `{"sequence":3}`, 409, nil)
	send("PUT", observation, "agent", `{"sequence":2,"resources":[{"id":"loop","parent":"loop","kind":"volume","name":"test","state":"unknown"}]}`, 400, nil)
	exec(`UPDATE cmp_local_connectors SET last_seen_at=statement_timestamp()-interval '2 minutes'`)
	var offline localruntime.Snapshot
	send("GET", target, "viewer", "", 200, &offline)
	if offline.Status != "offline" || len(offline.Resources) != 1 || offline.ObservedAt == nil {
		t.Fatalf("offline snapshot: %+v", offline)
	}
	send("PUT", observation, "agent", `{"sequence":2}`, 200, nil)
	var online localruntime.Snapshot
	send("GET", target, "viewer", "", 200, &online)
	if online.Status != "online" || len(online.Resources) != 1 || !offline.ObservedAt.Equal(*online.ObservedAt) {
		t.Fatalf("heartbeat changed snapshot: %+v", online)
	}
	send("GET", observation, "viewer", "", 403, nil)
	send("GET", observation, "agent", "", 200, nil)
	profilePath := localAgentFixture(t, tokens["agent"])
	server := httptest.NewTLSServer(api)
	defer server.Close()
	collect := func() error {
		return localruntime.Run(ctx, []string{"collect", "tenant", "project", "mac", profilePath},
			server.URL, "", nil, io.Discard, server.Client().Transport)
	}
	if err := collect(); err != nil {
		t.Fatal(err)
	}
	send("GET", target, "viewer", "", 200, &online)
	if online.Sequence != 3 || len(online.Resources) != 1 || online.Resources[0].ID != "colima-profile:fixture" {
		t.Fatalf("collector did not publish its profile: %+v", online)
	}
	assertPodMonitorScopes(t, db, send)
	assertContainerMonitor(t, db, send)
	assertLiveContainerMonitor(t, db, server, tokens["agent"], send, os.Getenv("CLOUD_MANAGER_LIVE_CONTAINER_PROFILE"), "container_sources", "docker", true)
	assertLiveContainerMonitor(t, db, server, tokens["agent"], send, os.Getenv("CLOUD_MANAGER_LIVE_CONTAINERD_PROFILE"), "containerd_sources", "containerd", true)

	operations := target + "/operations"
	claim := target + "/operation-claim"
	hash := strings.Repeat("1", 64)
	plan := localruntime.OperationPlan{Kind: "compose", Target: "dev", Action: "start", SHA256: hash, Version: "v1", ArtifactSHA256: strings.Repeat("a", 64)}
	payload, err := json.Marshal(localruntime.OperationInput{ID: "compose-start", Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	key := operations + "/compose-start"
	send("POST", operations, "viewer", string(payload), 403, nil)
	send("POST", operations, "admin", string(payload), 201, nil)
	send("POST", operations, "admin", string(payload), 201, nil)
	send("POST", operations, "admin", strings.Replace(string(payload), `"action":"start"`, `"action":"stop"`, 1), 409, nil)
	send("POST", claim, "viewer", "", 403, nil)
	var work localruntime.OperationWork
	send("POST", claim, "agent", "", 200, &work)
	if work.Mode != "idle" {
		t.Fatalf("unapproved operation was claimable: %+v", work)
	}
	review := `{"action":"approve","sha256":"` + hash + `"}`
	send("PUT", key+"/review", "admin", review, 403, nil)
	send("PUT", key+"/review", "reviewer", strings.ReplaceAll(review, hash, strings.Repeat("2", 64)), 409, nil)
	send("PUT", key+"/review", "reviewer", review, 200, nil)
	results := make(chan *httptest.ResponseRecorder, 6)
	for range cap(results) {
		go func() {
			r := httptest.NewRequest("POST", claim, nil)
			r.Header.Set("Authorization", "Bearer "+tokens["agent"])
			w := httptest.NewRecorder()
			api.ServeHTTP(w, r)
			results <- w
		}()
	}
	executions := 0
	for range cap(results) {
		w := <-results
		if w.Code != 200 {
			t.Fatalf("claim status: %d %s", w.Code, w.Body.String())
		}
		testsupport.DecodeProjectData(t, w, &work)
		if work.Mode == "execute" {
			executions++
		}
	}
	if executions != 1 {
		t.Fatalf("received %d dispatch grants", executions)
	}
	exec(`UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'`)
	send("POST", claim, "agent", "", 200, &work)
	if work.Mode != "observe" || work.Operation.ID != "compose-start" {
		t.Fatalf("lost response must lead to observation only: %+v", work)
	}
	unverified := `{"sha256":"` + hash + `","status":"uncertain","state":"unverified"}`
	send("PUT", key+"/receipt", "agent", unverified, 200, nil)
	receipt := `{"sha256":"` + hash + `","status":"succeeded","state":"running"}`
	send("PUT", key+"/receipt", "viewer", receipt, 403, nil)
	accepted := send("PUT", key+"/receipt", "agent", receipt, 200, nil)
	if replayed := send("PUT", key+"/receipt", "agent", receipt, 200, nil); replayed != accepted {
		t.Fatal("receipt replay changed the result")
	}
	send("PUT", key+"/receipt", "agent", unverified, 409, nil)
	send("GET", key, "viewer", "", 200, nil)
	send("GET", key, "outsider", "", 403, nil)
	var deliveryPage localruntime.OperationPage
	send("GET", operations, "viewer", "", 200, &deliveryPage)
	if len(deliveryPage.Items) != 1 || deliveryPage.Items[0].ID != "compose-start" ||
		deliveryPage.Items[0].Receipt == nil || deliveryPage.Items[0].Receipt.State != "running" {
		t.Fatalf("operation list does not show the persisted receipt: %+v", deliveryPage)
	}
	send("GET", operations+"?after=compose-start", "viewer", "", 200, &deliveryPage)
	if len(deliveryPage.Items) != 0 {
		t.Fatalf("operation cursor repeated an item: %+v", deliveryPage)
	}
	send("GET", operations+"?after=compose-start&after=again", "viewer", "", 400, nil)
	send("GET", operations, "outsider", "", 403, nil)
	send("GET", strings.Replace(operations, "/project/local-connectors/", "/other/local-connectors/", 1), "admin", "", 404, nil)

	application := localruntime.OperationPlan{
		Kind: "kubernetes-release", Target: "app", Version: "v1", Action: "rollback",
		SHA256: strings.Repeat("b", 64), ArtifactSHA256: strings.Repeat("c", 64), BaselineSHA256: strings.Repeat("d", 64),
	}
	request := func(id string, plan localruntime.OperationPlan) string {
		body, err := json.Marshal(localruntime.OperationInput{ID: id, Plan: plan})
		if err != nil {
			t.Fatal(err)
		}
		send("POST", operations, "admin", string(body), 201, nil)
		return operations + "/" + id
	}
	appReview := func(path, sha string, status int) {
		send("PUT", path+"/review", "reviewer", `{"action":"approve","sha256":"`+sha+`"}`, status, nil)
	}
	rollback := request("rollback-v1", application)
	appReview(rollback, application.SHA256, 409)
	deploy := application
	deploy.Action, deploy.SHA256 = "deploy", strings.Repeat("e", 64)
	deployPath := request("deploy-v1", deploy)
	appReview(deployPath, deploy.SHA256, 200)
	send("POST", claim, "agent", "", 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != "deploy-v1" {
		t.Fatalf("deployment was not dispatched: %+v", work)
	}
	send("PUT", deployPath+"/receipt", "agent", `{"sha256":"`+deploy.SHA256+`","status":"succeeded","state":"running"}`, 200, nil)
	drift := application
	drift.ArtifactSHA256 = strings.Repeat("f", 64)
	driftPath := request("rollback-drift", drift)
	appReview(driftPath, drift.SHA256, 409)
	managedProfile, calls, managedPlan := managedLocalVMFixture(t, tokens["agent"])
	managedOp := request("managed-fixture-start", managedPlan)
	appReview(managedOp, managedPlan.SHA256, 200)
	readManaged := func() localruntime.Operation {
		var op localruntime.Operation
		send("GET", managedOp, "viewer", "", 200, &op)
		return op
	}
	runManagedLocalAgent(t, server, managedProfile, readManaged)
	exec(`UPDATE cmp_local_operations SET status='approved',claim_until=NULL,receipt=NULL WHERE operation_id='managed-fixture-start'`)
	runManagedLocalAgent(t, server, managedProfile, readManaged)
	if data, err := os.ReadFile(calls); err != nil || string(data) != "start\n" {
		t.Fatalf("restored operation replayed the native start: %q, %v", data, err)
	}

	appReview(rollback, application.SHA256, 200)

	send("POST", claim, "agent", "", 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != "rollback-v1" {
		t.Fatalf("approved rollback was not claimable: %+v", work)
	}
	authorization := `{"sha256":"` + application.SHA256 + `"}`
	send("POST", rollback+"/authorize", "viewer", authorization, 403, nil)
	send("POST", rollback+"/authorize", "agent", authorization, 200, nil)
	exec(`UPDATE cmp_memberships SET active=false WHERE principal_id='reviewer'`)
	send("POST", rollback+"/authorize", "agent", authorization, 403, nil)
	exec(`UPDATE cmp_memberships SET active=true WHERE principal_id='reviewer'`)
	exec(`UPDATE cmp_operation_recovery_fence SET generation=1,frozen=true,cutoff_at=clock_timestamp() WHERE singleton`)
	send("POST", rollback+"/authorize", "agent", authorization, 409, nil)
	exec(`UPDATE cmp_operation_recovery_fence SET frozen=false WHERE singleton`)
	exec(`UPDATE cmp_local_operations SET status='approved',claim_until=NULL WHERE operation_id='rollback-v1'`)
	send("POST", claim, "agent", "", 200, &work)
	if work.Mode != "idle" {
		t.Fatalf("pre-fence operation received execution authorization after recovery: %+v", work)
	}

	for _, pending := range []struct {
		kind, action, state string
		baseline            bool
	}{
		{"compose", "install", "running", false},
		{"kubernetes-install", "install", "running", true},
		{"site-gateway", "apply", "running", true},
		{"site-postgres-restore", "restore", "restored", true},
		{"site-content", "publish", "published", false},
		{"site-systemd", "restart", "running", true},
	} {
		plan := localruntime.OperationPlan{Kind: pending.kind, Target: "delivery-fixture",
			Action: pending.action, Version: "v1", SHA256: hash, ArtifactSHA256: strings.Repeat("a", 64)}
		if pending.baseline {
			plan.BaselineSHA256 = strings.Repeat("b", 64)
		}
		path := request(pending.kind+"-fixture", plan)
		appReview(path, hash, 200)
		work = localruntime.OperationWork{}
		send("POST", claim, "agent", "", 200, &work)
		if work.Mode != "execute" || work.Operation == nil || work.Operation.Plan != plan {
			t.Fatalf("approved operation %s was not claimable: %+v", pending.kind, work)
		}
		send("POST", path+"/authorize", "agent", `{"sha256":"`+hash+`"}`, 200, nil)
		receipt := `{"sha256":"` + hash + `","status":"succeeded","state":"` + pending.state + `"}`
		var completed localruntime.Operation
		send("PUT", path+"/receipt", "agent", receipt, 200, &completed)
		if completed.Receipt == nil || completed.Receipt.State != pending.state {
			t.Fatalf("invalid receipt for %s: %+v", pending.kind, completed.Receipt)
		}
	}

	var previous localruntime.Connector
	send("GET", observation, "agent", "", 200, &previous)
	details := hostMetricFixture(t)
	host := []localruntime.Resource{{ID: "linux-host:fixture", Kind: "linux-host", Name: "host-fixture", State: "running", Host: details,
		Utilization: &localruntime.Utilization{Source: "linux-proc", MeasuredAt: time.Now().UTC(), WindowMS: 1000, CPUMilli: 210, MemoryBytes: 4096}}}
	hostReport, err := json.Marshal(localruntime.Report{Sequence: previous.Sequence + 1, Resources: &host})
	if err != nil {
		t.Fatal(err)
	}
	send("PUT", observation, "agent", string(hostReport), 200, nil)
	send("PUT", observation, "agent", string(hostReport), 200, nil)
	var series localruntime.HostHistory
	send("GET", target+"/host-history?resource=linux-host%3Afixture&window=1h", "viewer", "", 200, &series)
	if series.Step != 60 || len(series.Items) != 1 || series.Items[0].CPUMilli != 210 || series.Items[0].Samples != 1 {
		t.Fatalf("unexpected Linux usage history: %+v", series)
	}
	send("GET", target+"/host-history?resource=linux-host%3Afixture&window=1h", "outsider", "", 403, nil)
	assertHostMetricHistory(t, target, details, send)
	assertHostServiceRollup(t, db, target, send)
	assertAnchoredServiceRestartHistory(t, db, target, send)
	assertWebsiteTraffic(t, target, send)
	assertWebsiteTrafficRules(t, db, target, send)
	assertAlertNotificationGroups(t, db, send)
	assertWebsiteTrafficWatch(t, db, server, tokens["agent"], target, send)
	assertWorkspaceReads(t, db, server, tokens["agent"], target, send)

	send("DELETE", target, "viewer", "", 403, nil)
	const planSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const fleetTemplate = `{"sequence":4,"resources":[
	{"id":"fleet:lab","kind":"k3s-fleet","name":"lab","runtime":"v1.34.11+k3s1","state":"running","fleet":{"plan_sha256":"` + planSHA + `","observed_at":"2026-01-01T00:00:00Z","api_ready":true}},
	{"id":"fleet:lab:node-a","parent":"fleet:lab","kind":"k3s-fleet-node","name":"node-a","state":"running",
	"fleet":{"observed_at":"2026-01-01T00:00:00Z","role":"agent","system_uuid":"abcd1234-ab01-412a-9f9f-000000000120",
	"rack":"rack-1","power":"on","hardware":"ok","host":"reachable","node":"ready","service":"active",
	"metrics":{"network_receive_drops_total":7},"timeline":[{"at":"2026-01-01T00:00:00Z","layer":"node","state":"ready"}]}}]}`
	var beforeFleet localruntime.Connector
	send("GET", observation, "agent", "", 200, &beforeFleet)
	fleetSeq := beforeFleet.Sequence + 1
	fleetReport := strings.Replace(fleetTemplate, `"sequence":4`, `"sequence":`+strconv.FormatInt(fleetSeq, 10), 1)
	send("PUT", observation, "agent", strings.Replace(fleetReport, `"plan_sha256":"`+planSHA+`",`, "", 1), 200, nil)
	fleetSeq++
	fleetReport = strings.Replace(fleetTemplate, `"sequence":4`, `"sequence":`+strconv.FormatInt(fleetSeq, 10), 1)
	send("PUT", observation, "agent", strings.ReplaceAll(fleetReport, "network_receive_drops_total", "arbitrary"), 400, nil)
	send("PUT", observation, "agent", strings.Replace(fleetReport, `"plan_sha256":"`+planSHA+`"`, `"plan_sha256":"invalid"`, 1), 400, nil)
	fleetReceipt := send("PUT", observation, "agent", fleetReport, 200, nil)
	if replay := send("PUT", observation, "agent", fleetReport, 200, nil); replay != fleetReceipt {
		t.Fatal("fleet observation retry changed the receipt")
	}
	var fleetSnapshot localruntime.Snapshot
	send("GET", target, "viewer", "", 200, &fleetSnapshot)
	if fleetSnapshot.Sequence != fleetSeq || len(fleetSnapshot.Resources) != 2 || fleetSnapshot.Resources[0].Fleet == nil ||
		fleetSnapshot.Resources[0].Fleet.PlanSHA256 != planSHA || fleetSnapshot.Resources[0].Runtime != "v1.34.11+k3s1" || fleetSnapshot.Resources[1].Fleet == nil ||
		fleetSnapshot.Resources[1].Fleet.Rack != "rack-1" || len(fleetSnapshot.Resources[1].Fleet.Timeline) != 1 {
		t.Fatalf("fleet observation was not recoverable: %+v", fleetSnapshot)
	}
	fleetChanged := strings.Replace(fleetTemplate, `"sequence":4`, `"sequence":`+strconv.FormatInt(fleetSeq+1, 10), 1)
	fleetChanged = strings.Replace(fleetChanged, `"api_ready":true`, `"api_ready":false`, 1)
	fleetChanged = strings.Replace(fleetChanged, `"node":"ready"`, `"node":"not_ready"`, 1)
	send("PUT", observation, "agent", fleetChanged, 200, nil)
	replaced := strings.Replace(fleetChanged, `"sequence":`+strconv.FormatInt(fleetSeq+1, 10), `"sequence":`+strconv.FormatInt(fleetSeq+2, 10), 1)
	replaced = strings.Replace(replaced, "abcd1234-ab01-412a-9f9f-000000000120", "abcd1234-ab01-412a-9f9f-000000000121", 1)
	send("PUT", observation, "agent", replaced, 200, nil)
	var timeline localruntime.DiagnosticTimelinePage
	send("GET", target+"/diagnostics?source=fleet", "viewer", "", 200, &timeline)
	if !diagnosticContains(timeline, "fleet", "fleet_state_changed", "not_ready") ||
		!diagnosticContains(timeline, "fleet", "fleet_identity_changed", "") {
		t.Fatalf("fleet diagnostics lost a health or identity transition: %+v", timeline)
	}
	send("GET", "/v1/tenants/tenant/projects/other/local-connectors/mac", "admin", "", 404, nil)
	send("DELETE", target, "admin", "", 200, nil)
	send("DELETE", target, "admin", "", 200, nil)
	send("PUT", observation, "agent", `{"sequence":4,"resources":[]}`, 403, nil)

	var events int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_project_audit
		WHERE resource_kind='local_connector' AND subject_id='mac'`).Scan(&events); err != nil || events != 2 {
		t.Fatalf("audit events = %d, err = %v", events, err)
	}
	assertTargetOperationLeases(t, db, send)
}

func localAgentFixture(t *testing.T, token string) string {
	t.Helper()
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	binary := filepath.Join(dir, "collector")
	profile := filepath.Join(dir, "profile.json")
	if err := os.WriteFile(tokenFile, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, []byte(`#!/bin/sh
printf '%s\n' '{"name":"fixture","status":"Running","cpus":2}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := `{"token_file":"` + tokenFile + `","colima":{"binary":"` + binary + `","names":["fixture"]}}`
	if err := os.WriteFile(profile, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	return profile
}
