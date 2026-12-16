package apitest

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

type nativeProjectCase struct{ id, action, preview string }

func TestNativeProjectWebReleaseApproval(t *testing.T) {
	cases := []nativeProjectCase{
		{"00000000-0000-4000-8000-000000000058", "start", "ready"},
		{"00000000-0000-4000-8000-000000000059", "stop", "ready"},
		{"00000000-0000-4000-8000-000000000060", "restart", "ready"},
		{"00000000-0000-4000-8000-000000000061", "rollback", "ineligible"},
		{"00000000-0000-4000-8000-000000000062", "deploy", "ready"},
		{"00000000-0000-4000-8000-000000000063", "rollback", "ready"},
		{"00000000-0000-4000-8000-000000000064", delivery.ServiceEnableAtBoot, "ready"},
		{"00000000-0000-4000-8000-000000000065", delivery.ServiceDisableAtBoot, "ready"},
	}
	testNativeProjectWebApproval(t, nativeProjectWebFixtures(t), cases)
}

func TestNativeProjectRegistrationApproval(t *testing.T) {
	path := os.Getenv("CMP_TEST_PROJECT_REGISTRATION_PLAN")
	if path == "" {
		t.Skip("requires a registration plan from the systemd integration test")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var plans map[string]localruntime.OperationPlan
	if err := json.Unmarshal(raw, &plans); err != nil {
		t.Fatal(err)
	}
	plans["register-upload-missing"] = plans["register-uploaded"]
	cases := []nativeProjectCase{
		{"00000000-0000-4000-8000-000000000078", "register", "ready"},
		{"00000000-0000-4000-8000-000000000079", "deploy", "ready"},
		{"00000000-0000-4000-8000-000000000080", "register-v2", "ready"},
		{"00000000-0000-4000-8000-000000000081", "deploy-v2", "ready"},
		{"00000000-0000-4000-8000-000000000082", "rollback", "ready"},
		{"00000000-0000-4000-8000-000000000083", "retire", "ready"},
		{"00000000-0000-4000-8000-000000000084", "reclaim", "ready"},
		{"00000000-0000-4000-8000-000000000085", "reclaim-protected", "ready"},
		{"00000000-0000-4000-8000-000000000087", "register-upload-missing", "ready"},
		{"00000000-0000-4000-8000-000000000088", "register-uploaded", "ready"},
		{"00000000-0000-4000-8000-000000000089", "backup-data", "ready"},
	}
	if path := os.Getenv("CMP_TEST_PROJECT_DATA_RECLAIM_PLAN"); path != "" {
		if os.Getenv("CMP_TEST_PROJECT_DATA_BACKUP_PROOF") == "" {
			t.Fatal("requires the backup receipt for the site reclaim plan")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var plan localruntime.OperationPlan
		if err := json.Unmarshal(raw, &plan); err != nil {
			t.Fatal(err)
		}
		plans[delivery.ProjectDataReclaim] = plan
		cases = append(cases, nativeProjectCase{"00000000-0000-4000-8000-000000000091", delivery.ProjectDataReclaim, "ready"})
	}
	if path := os.Getenv("CMP_TEST_PROJECT_DATA_RESTORE_FIXTURE"); path != "" {
		fixture := readNativeProjectRestore(t, path)
		plans[delivery.ProjectDataRestore] = fixture.Plan
		cases = append(cases, nativeProjectCase{fixture.Proof.OperationID, delivery.ProjectDataRestore, "ready"})
	}
	if path := os.Getenv("CMP_TEST_PROJECT_DATA_SEED_FIXTURE"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var fixture map[string]localruntime.OperationPlan
		if err := json.Unmarshal(raw, &fixture); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []nativeProjectCase{
			{"00000000-0000-4000-8000-000000000096", delivery.ProjectDataSeed, "ready"},
			{"00000000-0000-4000-8000-000000000097", "register-recovered", "ready"},
			{"00000000-0000-4000-8000-000000000098", "deploy-recovered", "ready"},
		} {
			plans[tc.action] = fixture[tc.action]
			cases = append(cases, tc)
		}
	}
	testNativeProjectWebApproval(t, plans, cases)
}

func testNativeProjectWebApproval(t *testing.T, plans map[string]localruntime.OperationPlan, cases []nativeProjectCase) {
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
	send := func(method, path, actor string, body any, want int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		if body != nil {
			req = httptest.NewRequest(method, path, strings.NewReader(workspaceJSON(t, body)))
		}
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s as %s returned %d, want %d: %s", method, path, actor, rec.Code, want, rec.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, rec, out)
		}
	}
	const preflight = editConnector + "/project-release-preflights"
	const claimURL = editConnector + "/project-release-preflight-claim"
	const operations = editConnector + "/operations"
	const claimOperation = editConnector + "/operation-claim"
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)
	send("GET", editConnector+"/project-release-targets", "viewer", nil, 403, nil)
	for _, tc := range cases {
		plan := plans[tc.action]
		if strings.HasPrefix(tc.action, "register-upload") && os.Getenv("CMP_TEST_PROJECT_ARTIFACT_FILE") == "" {
			continue
		}
		if tc.action == "backup-data" && os.Getenv("CMP_TEST_PROJECT_DATA_BACKUP_PROOF") == "" {
			continue
		}
		var manifest struct {
			Target      json.RawMessage
			DataReclaim struct {
				Source json.RawMessage
			} `json:"data_reclaim"`
			DataSeed struct {
				Project string
				Source  delivery.ProjectDataSeedSource
			} `json:"data_seed"`
			DataRestore struct {
				Source json.RawMessage
				Plan   struct {
					ReferenceAt time.Time `json:"reference_at"`
				}
			} `json:"data_restore"`
			Registration struct {
				Draft delivery.ProjectRegistrationDraft
			}
		}
		if err := json.Unmarshal([]byte(plan.Manifest), &manifest); err != nil {
			t.Fatal(err)
		}
		var target struct {
			Name, Version, Generation string
			Registration              delivery.ProjectRegistrationPolicy
		}
		if err := json.Unmarshal(manifest.Target, &target); err != nil {
			t.Fatal(err)
		}
		identity := []string{"native-project", target.Name, target.Version, plan.Action}
		if plan.Action == "register" {
			identity = append(identity, target.Registration.NamePrefix)
		}
		key := composeFixtureDigest(strings.Join(identity, "\x00"))
		targets := map[string]json.RawMessage{key: manifest.Target}
		empty := map[string]string{}
		item := preflight + "/" + tc.id
		op := operations + "/" + tc.id
		if tc.action == "register-uploaded" {
			publishNativeProjectUpload(t, send, manifest.Registration.Draft.Upload, os.Getenv("CMP_TEST_PROJECT_ARTIFACT_FILE"))
		}
		send("POST", claimURL, "agent", targets, 200, nil)
		input := map[string]any{"id": tc.id, "profile": key, "generation": target.Generation}
		if plan.Action == delivery.ProjectDataSeed {
			send("POST", preflight, "admin", input, 409, nil)
			bad := manifest.DataSeed.Source
			bad.TreeSHA = composeFixtureDigest("different restore tree")
			input["data_seed"] = map[string]any{"project": manifest.DataSeed.Project, "source": bad}
			send("POST", preflight, "admin", input, 409, nil)
			input["data_seed"] = map[string]any{"project": manifest.DataSeed.Project, "source": manifest.DataSeed.Source}
			send("POST", preflight, "viewer", input, 403, nil)
		}
		if plan.Action == delivery.ProjectDataRestore {
			send("POST", preflight, "admin", input, 409, nil)
			input["data_restore"] = map[string]any{"source": manifest.DataRestore.Source, "reference_at": manifest.DataRestore.Plan.ReferenceAt}
			alterNativeProjectBackupReceipt(t, db, true)
			send("POST", preflight, "admin", input, 409, nil)
			alterNativeProjectBackupReceipt(t, db, false)
		}
		if plan.Action == delivery.ProjectDataReclaim {
			send("POST", preflight, "admin", input, 409, nil)
			input["data_reclaim"] = manifest.DataReclaim.Source
			send("POST", preflight, "viewer", input, 403, nil)
			alterNativeProjectBackupReceipt(t, db, true)
			send("POST", preflight, "admin", input, 409, nil)
			alterNativeProjectBackupReceipt(t, db, false)
		}
		if plan.Action == "register" {
			invalid := manifest.Registration.Draft
			invalid.Limits.CPUMilli = target.Registration.Limits.CPUMilli + 1
			input["registration"] = invalid
			send("POST", preflight, "admin", input, 409, nil)
			if target.Registration.MaxStopTimeoutSeconds != 0 {
				invalid = manifest.Registration.Draft
				invalid.StopTimeoutSeconds = target.Registration.MaxStopTimeoutSeconds + 1
				input["registration"] = invalid
				status := 400
				if invalid.Valid() {
					status = 409
				}
				send("POST", preflight, "admin", input, status, nil)
			}
			input["registration"] = manifest.Registration.Draft
			send("POST", preflight, "viewer", input, 403, nil)
		}
		send("POST", preflight, "admin", input, 201, nil)
		var claim struct{ Lease string }
		send("POST", claimURL, "agent", targets, 200, &claim)
		if claim.Lease == "" {
			t.Fatal("missing preflight lease")
		}
		send("POST", item+"/renew", "agent", map[string]any{"lease": claim.Lease, "targets": targets}, 200, nil)
		receiptInput := map[string]any{"lease": claim.Lease, "status": "ready", "plan": plan}
		if tc.action == "register-upload-missing" {
			send("PUT", item+"/receipt", "agent", receiptInput, 409, nil)
			continue
		}
		if plan.Action == delivery.ProjectDataReclaim {
			alterNativeProjectBackupReceipt(t, db, true)
			send("PUT", item+"/receipt", "agent", receiptInput, 409, nil)
			alterNativeProjectBackupReceipt(t, db, false)
		}
		send("PUT", item+"/receipt", "agent", receiptInput, 200, nil)
		var displayed localruntime.ConnectorPreflightState
		send("GET", item, "admin", nil, 200, &displayed)
		if displayed.Status != tc.preview || (displayed.Plan != nil) != (tc.preview == "ready") {
			t.Fatalf("unexpected preview: %+v", displayed)
		}
		fingerprint := map[string]string{"sha256": plan.SHA256}
		if tc.preview != "ready" {
			send("POST", item+"/submit", "admin", fingerprint, 409, nil)
			continue
		}
		send("POST", operations, "admin", localruntime.OperationInput{ID: tc.id, Plan: plan}, 400, nil)
		send("POST", item+"/submit", "admin", fingerprint, 201, nil)
		if tc.action == "rollback" {
			// 模拟提交响应丢失，浏览器核对操作单时原预检已经过期。
			var expiredID string
			err := db.QueryRowContext(t.Context(), `UPDATE cmp_local_project_release_preflights
				SET expires_at=statement_timestamp()-interval '1 second'
				WHERE connector_id='site' AND id=$1 RETURNING id`, tc.id).Scan(&expiredID)
			if err != nil {
				t.Fatal(err)
			}
			send("GET", item, "admin", nil, 404, nil)
			var recovered localruntime.Operation
			send("GET", op, "admin", nil, 200, &recovered)
			if recovered.ID != expiredID || recovered.Plan != plan || recovered.Status != "requested" {
				t.Fatal("原操作单与已提交的回滚计划不一致")
			}
		}
		review := localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}
		send("PUT", op+"/review", "admin", review, 403, nil)
		send("POST", claimURL, "agent", empty, 200, nil)
		send("PUT", op+"/review", "reviewer", review, 409, nil)
		send("POST", claimURL, "agent", targets, 200, nil)
		if tc.action == "reclaim-protected" {
			send("PUT", op+"/review", "reviewer", review, 409, nil)
			continue
		}
		send("PUT", op+"/review", "reviewer", review, 200, nil)
		var unleased, work localruntime.OperationWork
		send("POST", claimOperation, "agent", nil, 200, &unleased)
		if unleased.Mode != "idle" {
			t.Fatal("browser plan was dispatched by the unleased operation queue")
		}
		send("POST", claimOperation+"?mode=target", "agent", nil, 200, &work)
		if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != tc.id || work.Lease == "" {
			t.Fatal("missing release operation lease")
		}
		lease := map[string]string{"lease": work.Lease, "sha256": plan.SHA256}
		result := "running"
		switch plan.Action {
		case "register":
			result = "registered"
		case "retire":
			result = "retired"
		case "reclaim":
			result = "reclaimed"
		case "backup-data":
			result = "data_backed_up"
		case delivery.ProjectDataReclaim:
			result = "data_reclaimed"
		case delivery.ProjectDataRestore:
			result = "data_restored"
		case delivery.ProjectDataSeed:
			result = "data_seeded"
		case "stop":
			result = "stopped"
		case delivery.ServiceEnableAtBoot:
			result = delivery.ServiceBootEnabled
		case delivery.ServiceDisableAtBoot:
			result = delivery.ServiceBootDisabled
		}
		receipt := map[string]string{"lease": work.Lease, "sha256": plan.SHA256, "status": "succeeded", "state": result}
		send("PUT", op+"/receipt", "agent", receipt, 409, nil)
		send("POST", claimURL, "agent", empty, 200, nil)
		send("POST", op+"/authorize", "agent", lease, 409, nil)
		send("POST", claimURL, "agent", targets, 200, nil)
		if plan.Action == delivery.ProjectDataReclaim {
			alterNativeProjectBackupReceipt(t, db, true)
			send("POST", op+"/authorize", "agent", lease, 409, nil)
			alterNativeProjectBackupReceipt(t, db, false)
		}
		send("POST", op+"/authorize", "agent", lease, 200, nil)
		if plan.Action == delivery.ProjectDataReclaim {
			lease = observeProjectDataReclaim(t, db, send, tc.id, op, claimURL, claimOperation, plan, work, targets)
			receipt["lease"] = lease["lease"]
		}
		if delivery.ServiceStartupAction(plan.Action) || plan.Action == "register" || plan.Action == "retire" || plan.Action == "reclaim" {
			send("PUT", op+"/receipt", "agent", map[string]string{"lease": work.Lease, "sha256": plan.SHA256,
				"status": "succeeded", "state": "running"}, 409, nil)
		}
		if delivery.ProjectServiceAction(tc.action) {
			send("PUT", op+"/receipt", "agent", map[string]string{"lease": work.Lease, "sha256": plan.SHA256,
				"status": "rejected", "state": "rolled_back"}, 409, nil)
		}
		if plan.Action == delivery.ProjectDataSeed {
			send("POST", op+"/renew", "agent", lease, 200, nil)
			send("POST", op+"/authorize", "agent", lease, 200, nil)
			send("PUT", op+"/receipt", "agent", map[string]string{"lease": work.Lease, "sha256": plan.SHA256,
				"status": "succeeded", "state": "running"}, 409, nil)
		}
		var finished localruntime.Operation
		switch plan.Action {
		case delivery.ProjectDataBackup:
			if work.Operation.RunUntil == nil || time.Until(*work.Operation.RunUntil) < 100*time.Minute {
				t.Fatal("data backup did not receive a long-running lease")
			}
			send("POST", op+"/renew", "agent", lease, 200, nil)
			send("PUT", op+"/receipt", "agent", receipt, 409, nil)
			raw, err := os.ReadFile(os.Getenv("CMP_TEST_PROJECT_DATA_BACKUP_PROOF"))
			if err != nil {
				t.Fatal(err)
			}
			var proof delivery.ProjectDataBackupEvidence
			if err := json.Unmarshal(raw, &proof); err != nil {
				t.Fatal(err)
			}
			send("PUT", op+"/receipt", "agent", map[string]any{"lease": work.Lease, "sha256": plan.SHA256,
				"status": "succeeded", "state": result, "project_data_backup": proof}, 200, &finished)
			if finished.Receipt == nil || finished.Receipt.ProjectDataBackup == nil || *finished.Receipt.ProjectDataBackup != proof {
				t.Fatalf("missing site backup evidence: %+v", finished.Receipt)
			}
		case delivery.ProjectDataRestore:
			finished = settleNativeProjectRestore(t, send, op, work, plan)
		default:
			send("PUT", op+"/receipt", "agent", receipt, 200, &finished)
		}
		if finished.Status != "succeeded" || finished.Plan != plan || finished.Receipt == nil || finished.Receipt.State != result {
			t.Fatalf("unexpected terminal receipt: %+v", finished)
		}
	}
}

func nativeProjectWebFixtures(t *testing.T) map[string]localruntime.OperationPlan {
	t.Helper()
	plans := make(map[string]localruntime.OperationPlan)
	if path := os.Getenv("CMP_TEST_PROJECT_WEB_PLANS"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &plans); err != nil {
			t.Fatal(err)
		}
	} else {
		for _, action := range []string{"deploy", "rollback", "start", "stop", "restart", delivery.ServiceEnableAtBoot, delivery.ServiceDisableAtBoot} {
			artifact := strings.Repeat("a", 64)
			plan := localruntime.OperationPlan{Kind: "site-project-release", Target: "billing", Version: "v1", Action: action,
				ArtifactSHA256: artifact, BaselineSHA256: strings.Repeat("b", 64)}
			plan.Manifest = `{"target":{"name":"billing","version":"v1","generation":"` + strings.Repeat("c", 64) + `","runtime":"go","host_sha256":"` +
				strings.Repeat("d", 64) + `","artifact_sha256":"` + artifact + `","fragment_sha256":"` + strings.Repeat("e", 64) +
				`","memory_mib":64,"cpu_milli":300,"readiness_probe":true,"action":"` + action + `"},"intent_sha256":"` + strings.Repeat("f", 64) + `"`
			switch action {
			case "deploy":
				plan.Manifest += `,"previous_state":"absent"}`
			case "rollback":
				plan.Manifest += `,"previous_state":"active","previous_fragment_sha256":"` + strings.Repeat("9", 64) + `"}`
			case "start":
				plan.Manifest += `,"previous_state":"inactive","previous_fragment_sha256":"` + strings.Repeat("e", 64) + `"}`
			case delivery.ServiceEnableAtBoot:
				plan.Manifest += `,"previous_state":"active","previous_fragment_sha256":"` + strings.Repeat("e", 64) + `","previous_startup":"disabled"}`
			case delivery.ServiceDisableAtBoot:
				plan.Manifest += `,"previous_state":"inactive","previous_fragment_sha256":"` + strings.Repeat("e", 64) + `","previous_startup":"enabled"}`
			default:
				plan.Manifest += `,"previous_state":"active","previous_fragment_sha256":"` + strings.Repeat("e", 64) + `"}`
			}
			plan.SHA256 = composeFixtureDigest(strings.Join([]string{"native-project-console-v1", plan.Target, plan.Version,
				plan.Action, plan.ArtifactSHA256, plan.BaselineSHA256, plan.Manifest}, "\x00"))
			plans[action] = plan
		}
	}
	for _, action := range []string{"deploy", "rollback", "start", "stop", "restart"} {
		if plan := plans[action]; plan.Target == "" || plan.Target != plans["deploy"].Target || plan.Action != action {
			t.Fatalf("missing project %s plan", action)
		}
	}
	return plans
}
