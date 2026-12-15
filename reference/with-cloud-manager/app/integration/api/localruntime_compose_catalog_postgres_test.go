package apitest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestComposeCatalogPreflightApproval(t *testing.T) {
	t.Run("successful deployment", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "succeeded", "running", true, false, false)
	})
	t.Run("confirmed deployment failure", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "rejected", "compose_deployment_failed", true, false, false)
	})
	t.Run("private image preparation failure", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "rejected", "compose_image_preparation_failed", true, false, false)
	})
	t.Run("legacy approval without structured readback", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "succeeded", "running", false, false, false)
	})
	t.Run("configuration revision", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "succeeded", "running", true, true, false)
	})
	t.Run("uninstall with retained data", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "succeeded", "uninstalled", false, false, false)
	})
	t.Run("named volume cleanup", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "succeeded", "absent", false, false, false)
	})
	t.Run("rollback uses the same engine deployment history", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "succeeded", "running", false, false, true)
	})
}

func checkComposeCatalogPreflightApproval(t *testing.T, terminal, state string, diff, editing, rollback bool) {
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
	plan := composeCatalogApprovalFixture(t, state == "compose_image_preparation_failed", diff, rollback)
	if editing {
		plan = composeEditApprovalFixture(t, plan)
	}
	if state == "uninstalled" {
		plan = composeUninstallApprovalFixture(t, plan)
	}
	if state == "absent" {
		plan = composeVolumeApprovalFixture()
	}
	var manifest struct {
		Target    json.RawMessage
		Resolved  localruntime.ComposePlan
		Engine    string          `json:"engine_sha256"`
		Pull      []string        `json:"pull_images"`
		Diff      json.RawMessage `json:"config_diff"`
		Uninstall json.RawMessage `json:"uninstall"`
		Edit      *struct {
			Anchor json.RawMessage
			Draft  json.RawMessage
		} `json:"configuration_edit"`
	}
	if err := json.Unmarshal([]byte(plan.Manifest), &manifest); err != nil {
		t.Fatal(err)
	}
	scoped := state == "running" && diff && !editing || state == "absent" || rollback
	advertiseEngine := scoped || state == "running" && !diff
	legacyPlan := plan
	engine := manifest.Engine
	if engine == "" {
		engine = manifest.Resolved.EngineSHA256
	}
	advertisedTarget := manifest.Target
	if advertiseEngine {
		var target struct {
			Engine     string `json:"engine_sha256"`
			KeyVersion int    `json:"key_version"`
		}
		if err := json.Unmarshal(manifest.Target, &target); err != nil {
			t.Fatal(err)
		}
		encoded := strings.TrimSuffix(string(manifest.Target), "}")
		if target.Engine == "" {
			encoded += `,"engine_sha256":"` + engine + `"`
		}
		if target.KeyVersion == 0 {
			encoded += `,"key_version":2`
		}
		advertisedTarget = json.RawMessage(encoded + "}")
		if scoped {
			plan.Manifest = strings.Replace(plan.Manifest, string(manifest.Target), string(advertisedTarget), 1)
			plan.SHA256 = composeFixturePlanDigest(plan)
		}
	}
	catalogTarget := manifest.Target
	if manifest.Edit != nil {
		catalogTarget = manifest.Edit.Anchor
	}
	var target struct{ Version, Action, Generation, Runtime string }
	if err := json.Unmarshal(catalogTarget, &target); err != nil {
		t.Fatal(err)
	}
	key := composeFixtureDigest(strings.Join([]string{"compose-catalog-v1", plan.Target, target.Version, target.Action}, "\x00"))
	if plan.Kind == "compose-volume" {
		key = composeFixtureDigest(key + "\x00" + plan.Resource)
	}
	targets := map[string]json.RawMessage{key: catalogTarget}
	if advertiseEngine {
		scopedKey := composeFixtureDigest(strings.Join([]string{
			"compose-catalog-v2", plan.Target, target.Version, target.Action, target.Runtime, engine, plan.Resource,
		}, "\x00"))
		targets = map[string]json.RawMessage{scopedKey: advertisedTarget}
		if scoped {
			key = scopedKey
		}
	}
	const preflight = editConnector + "/compose-preflights"
	const claimURL = editConnector + "/compose-preflight-claim"
	const operations = editConnector + "/operations"
	const id = "00000000-0000-4000-8000-000000000051"
	input := map[string]any{"id": id, "profile": key, "generation": target.Generation}
	if manifest.Edit != nil {
		input["draft"] = manifest.Edit.Draft
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", json.RawMessage(registryPolicyObservation), 200, nil)
	send("GET", editConnector+"/compose-targets", "viewer", nil, 403, nil)
	send("POST", preflight, "admin", input, 409, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	if scoped {
		scope := map[string]string{"project": plan.Target, "runtime": target.Runtime, "engine_sha256": strings.Repeat("0", 64)}
		input["project_scope"] = scope
		send("POST", preflight, "admin", input, 409, nil)
		scope["engine_sha256"], scope["project"] = engine, "another-site"
		send("POST", preflight, "admin", input, 409, nil)
		scope["project"] = plan.Target
		scope["runtime"] = map[string]string{"docker": "podman", "podman": "docker"}[target.Runtime]
		send("POST", preflight, "admin", input, 409, nil)
		scope["runtime"] = target.Runtime
	}
	send("POST", preflight, "admin", input, 201, nil)
	send("POST", preflight, "admin", input, 201, nil)
	send("GET", preflight+"/"+id, "reviewer", nil, 403, nil)
	var claim struct {
		Work  map[string]json.RawMessage
		Lease string
	}
	send("POST", claimURL, "agent", targets, 200, &claim)
	if string(claim.Work["id"]) != workspaceJSON(t, id) || string(claim.Work["profile"]) != workspaceJSON(t, key) || claim.Lease == "" {
		t.Fatal("worker did not receive the version-bound preflight lease")
	}
	if scoped {
		var scope struct {
			Project string `json:"project"`
			Runtime string `json:"runtime"`
			Engine  string `json:"engine_sha256"`
		}
		if err := json.Unmarshal(claim.Work["project_scope"], &scope); err != nil {
			t.Fatal(err)
		}
		if scope.Project != plan.Target || scope.Runtime != target.Runtime || scope.Engine != engine {
			t.Fatalf("worker received a different project scope: %+v", scope)
		}
		if legacyPlan != plan {
			send("PUT", preflight+"/"+id+"/receipt", "agent",
				map[string]any{"lease": claim.Lease, "status": "ready", "plan": legacyPlan}, 409, nil)
		}
	}
	if manifest.Edit != nil {
		if len(claim.Work["draft"]) == 0 {
			t.Fatal("worker did not receive the requested configuration")
		}
		changed := plan
		var original struct{ Title string }
		if err := json.Unmarshal(manifest.Edit.Draft, &original); err != nil {
			t.Fatal(err)
		}
		if original.Title == "" {
			t.Fatal("configuration approval fixture requires a requested title")
		}
		draft := strings.Replace(string(manifest.Edit.Draft), workspaceJSON(t, original.Title), `"Unapproved draft"`, 1)
		changed.Manifest = strings.Replace(changed.Manifest, string(manifest.Edit.Draft), draft, 1)
		changed.SHA256 = composeFixturePlanDigest(changed)
		send("PUT", preflight+"/"+id+"/receipt", "agent",
			map[string]any{"lease": claim.Lease, "status": "ready", "plan": changed}, 409, nil)
	}
	send("PUT", preflight+"/"+id+"/receipt", "agent",
		map[string]any{"lease": claim.Lease, "status": "ready", "plan": plan}, 200, nil)
	send("POST", operations, "admin", localruntime.OperationInput{ID: id, Plan: plan}, 400, nil)
	send("POST", preflight+"/"+id+"/submit", "admin", map[string]string{"sha256": strings.Repeat("a", 64)}, 409, nil)
	if rollback {
		installed := composeCatalogApprovalFixture(t, false, false, false)
		otherEngine := installed
		otherEngine.Manifest = strings.ReplaceAll(installed.Manifest, engine, strings.Repeat("8", 64))
		diagnosticExec(t, db, `INSERT INTO cmp_local_operations
			(tenant_id,project_id,connector_id,operation_id,plan,requester,approver,status)
			VALUES ('tenant','project','site','rollback-baseline',$1::jsonb,'admin','reviewer','succeeded')`, workspaceJSON(t, otherEngine))
		send("POST", preflight+"/"+id+"/submit", "admin", map[string]string{"sha256": plan.SHA256}, 409, nil)
		diagnosticExec(t, db, `UPDATE cmp_local_operations SET plan=$1::jsonb WHERE operation_id='rollback-baseline'`,
			workspaceJSON(t, installed))
	} else if scoped {
		prior := plan
		prior.ArtifactSHA256 = strings.Repeat("9", 64)
		diagnosticExec(t, db, `INSERT INTO cmp_local_operations
			(tenant_id,project_id,connector_id,operation_id,plan,requester,approver,status)
			VALUES ('tenant','project','site','previous-engine',$1::jsonb,'admin','reviewer','succeeded')`, workspaceJSON(t, prior))
		send("POST", preflight+"/"+id+"/submit", "admin", map[string]string{"sha256": plan.SHA256}, 409, nil)
		prior.Manifest = strings.ReplaceAll(prior.Manifest, engine, strings.Repeat("8", 64))
		diagnosticExec(t, db, `UPDATE cmp_local_operations SET plan=$1::jsonb WHERE operation_id='previous-engine'`,
			workspaceJSON(t, prior))
	}
	send("POST", preflight+"/"+id+"/submit", "admin", map[string]string{"sha256": plan.SHA256}, 201, nil)
	send("POST", preflight+"/"+id+"/submit", "admin", map[string]string{"sha256": plan.SHA256}, 201, nil)
	review := localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256}
	send("PUT", operations+"/"+id+"/review", "admin", review, 403, nil)
	send("POST", claimURL, "agent", map[string]json.RawMessage{}, 200, nil)
	send("PUT", operations+"/"+id+"/review", "reviewer", review, 409, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	pauseSupported := len(manifest.Pull) != 0 && strings.Contains(plan.Manifest, "registry.example.test/")
	if pauseSupported {
		send("PUT", editConnector+"/registry-settings", "admin", json.RawMessage(registryPolicyChange(0, true)), 200, nil)
		send("PUT", operations+"/"+id+"/review", "reviewer", review, 409, nil)
		send("PUT", editConnector+"/registry-settings", "admin", json.RawMessage(registryPolicyChange(1, false)), 200, nil)
	}
	send("PUT", operations+"/"+id+"/review", "reviewer", review, 200, nil)
	var idle, work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim", "agent", nil, 200, &idle)
	if idle.Mode != "idle" {
		t.Fatal("protected Compose plan was claimed without a lease")
	}
	send("POST", editConnector+"/operation-claim?mode=target", "agent", nil, 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.Plan != plan || work.Lease == "" {
		t.Fatal("target worker did not receive the approved Compose plan")
	}
	lease := map[string]string{"lease": work.Lease, "sha256": plan.SHA256}
	result := map[string]any{"lease": work.Lease, "sha256": plan.SHA256, "status": terminal, "state": state}
	send("PUT", operations+"/"+id+"/receipt", "agent", result, 409, nil)
	send("POST", claimURL, "agent", map[string]json.RawMessage{}, 200, nil)
	send("POST", operations+"/"+id+"/authorize", "agent", lease, 409, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	if pauseSupported {
		send("PUT", editConnector+"/registry-settings", "admin", json.RawMessage(registryPolicyChange(2, true)), 200, nil)
		send("POST", operations+"/"+id+"/authorize", "agent", lease, 409, nil)
		send("PUT", editConnector+"/registry-settings", "admin", json.RawMessage(registryPolicyChange(3, false)), 200, nil)
	}
	send("POST", operations+"/"+id+"/authorize", "agent", lease, 200, nil)
	if plan.Kind != "compose-volume" {
		send("POST", operations+"/"+id+"/renew", "agent", lease, 200, nil)
	}

	if len(manifest.Diff) != 0 && (terminal == "succeeded" || state == "compose_deployment_failed") {
		send("PUT", operations+"/"+id+"/receipt", "agent", result, 409, nil)
		instance := localruntime.ComposeInstanceEvidence{Service: "web", ContainerID: strings.Repeat("1", 64),
			ImageID: strings.Repeat("2", 64), State: "running", Health: "healthy"}
		if state == "compose_deployment_failed" {
			instance.State, instance.Health = "created", "none"
		}
		evidence := localruntime.ComposeDeploymentEvidence{Configuration: strings.Repeat("3", 64),
			Services: []localruntime.ComposeInstanceEvidence{instance}}
		result["compose"] = evidence
		send("PUT", operations+"/"+id+"/receipt", "agent", result, 409, nil)
		var resolved struct {
			Plan localruntime.ComposePlan `json:"resolved"`
		}
		if err := json.Unmarshal([]byte(plan.Manifest), &resolved); err != nil {
			t.Fatal(err)
		}
		evidence.Configuration = resolved.Plan.ConfigSHA256
		result["compose"] = evidence
	}
	if len(manifest.Uninstall) != 0 {
		send("PUT", operations+"/"+id+"/receipt", "agent", result, 409, nil)
		var removal map[string]json.RawMessage
		if err := json.Unmarshal(manifest.Uninstall, &removal); err != nil {
			t.Fatal(err)
		}
		delete(removal, "retained_volumes")
		proof := map[string]any{"configuration_sha256": plan.ArtifactSHA256, "services": []any{}, "uninstall": removal}
		result["compose"] = proof
		send("PUT", operations+"/"+id+"/receipt", "agent", result, 409, nil)
		proof["uninstall"] = manifest.Uninstall
	}
	if len(manifest.Pull) == 0 {
		invalid := map[string]string{"lease": work.Lease, "sha256": plan.SHA256, "status": "rejected", "state": "compose_image_preparation_failed"}
		send("PUT", operations+"/"+id+"/receipt", "agent", invalid, 409, nil)
	}
	var completed localruntime.Operation
	send("PUT", operations+"/"+id+"/receipt", "agent", result, 200, &completed)
	if completed.Status != terminal || completed.WriteAuthorizedAt == nil || completed.Receipt == nil || completed.Receipt.State != state {
		t.Fatalf("approved deployment did not settle: %+v", completed)
	}
	send("PUT", operations+"/"+id+"/receipt", "agent", result, 200, nil)
	var binding struct {
		Target   struct{ Runtime string }
		Resolved localruntime.ComposePlan
		Engine   string `json:"engine_sha256"`
	}
	if err := json.Unmarshal([]byte(plan.Manifest), &binding); err != nil {
		t.Fatal(err)
	}
	if binding.Engine == "" {
		binding.Engine = binding.Resolved.EngineSHA256
	}
	query := url.Values{"runtime": {binding.Target.Runtime}, "engine_sha256": {binding.Engine}}
	var history localruntime.OperationPage
	send("GET", editConnector+"/compose-projects/"+plan.Target+"/operations?"+query.Encode(), "viewer", nil, 200, &history)
	expectedHistory := 1
	if rollback {
		expectedHistory = 2
	}
	if len(history.Items) != expectedHistory || history.Items[0].ID != id || history.Items[0].Receipt == nil || history.Items[0].Receipt.State != state {
		t.Fatalf("project history did not preserve the approved receipt: %+v", history)
	}
}

func composeFixtureDigest(body string) string {
	hash := sha256.Sum256([]byte(body))
	return hex.EncodeToString(hash[:])
}

func composeCatalogApprovalFixture(t *testing.T, pulls, diff, rollback bool) localruntime.OperationPlan {
	t.Helper()
	if path := os.Getenv("CMP_TEST_COMPOSE_CATALOG_PLAN_FILE"); path != "" && !rollback {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var p localruntime.OperationPlan
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	config, engine, generation, bundle := strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64), strings.Repeat("e", 64)
	p := localruntime.OperationPlan{Kind: "compose", Target: "catalog-site", Version: "v1", Action: "install",
		ArtifactSHA256: config, BaselineSHA256: strings.Repeat("f", 64)}
	if rollback {
		p.Action = "rollback"
	}
	resolved := localruntime.ComposePlan{Project: p.Target, Version: p.Version, Action: p.Action,
		Services: []string{"web"}, EngineSHA256: engine, ConfigSHA256: config}
	resolved.PlanSHA256 = composeFixtureDigest(workspaceJSON(t, resolved))
	target := `{"project":"catalog-site","version":"v1","template":"static-site","runtime":"docker","loopback_port":18881,"action":"` + p.Action + `","bundle_sha256":"` +
		bundle + `","generation":"` + generation + `"}`
	p.Manifest = `{"target":` + target + `,"resolved":` + workspaceJSON(t, resolved) + `,"instances_sha256":"` + engine + `"`
	if rollback {
		p.Manifest += `,"current_config_sha256":"` + strings.Repeat("f", 64) + `"`
	}
	p.Manifest += `,"dependencies_sha256":"` + engine + `","images":[{"service":"web","reference":"registry.example.test/team/python@sha256:` + bundle + `"}]`
	if pulls {
		p.Manifest += `,"pull_images":["web"]`
	}
	if diff {
		p.Manifest += `,"config_diff":{"baseline":"initial","changes":[{"path":"/services/web/image","change":"added","after":"registry.example.test/team/python@sha256:` + bundle + `"}]}`
	}
	p.Manifest += "}"
	p.SHA256 = composeFixturePlanDigest(p)
	return p
}

func composeFixturePlanDigest(p localruntime.OperationPlan) string {
	return composeFixtureDigest(strings.Join([]string{"site-compose-catalog-v1", p.Target, p.Version, p.Action, p.ArtifactSHA256, p.BaselineSHA256, p.Manifest}, "\x00"))
}

func composeVolumeApprovalFixture() localruntime.OperationPlan {
	p := localruntime.OperationPlan{Kind: "compose-volume", Target: "catalog-site", Version: "v1", Action: "remove-volume",
		Resource: "state", ArtifactSHA256: strings.Repeat("b", 64), BaselineSHA256: strings.Repeat("f", 64)}
	p.Manifest = `{"target":{"project":"catalog-site","version":"v1","template":"web-postgres","runtime":"podman","loopback_port":18881,"action":"remove-volume","bundle_sha256":"` +
		strings.Repeat("e", 64) + `","generation":"` + strings.Repeat("d", 64) + `","volume":"state"},"name":"catalog-site_state","engine_sha256":"` + strings.Repeat("c", 64) + `"}`
	p.SHA256 = composeFixturePlanDigest(p)
	return p
}

func composeEditApprovalFixture(t *testing.T, original localruntime.OperationPlan) localruntime.OperationPlan {
	t.Helper()
	if path := os.Getenv("CMP_TEST_COMPOSE_EDIT_PLAN"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var plan localruntime.OperationPlan
		if err := json.Unmarshal(raw, &plan); err != nil {
			t.Fatal(err)
		}
		return plan
	}
	baseSHA, baseGeneration, bundle := strings.Repeat("e", 64), strings.Repeat("d", 64), strings.Repeat("1", 64)
	oldVersion := original.Version
	original.Version, original.Action = "cfg-"+strings.Repeat("2", 60), "recreate"
	nextGeneration := composeFixtureDigest(strings.Join([]string{"compose-edit-v1", baseGeneration, original.Version, bundle}, "\x00"))
	config, engine := original.ArtifactSHA256, strings.Repeat("c", 64)
	resolved := localruntime.ComposePlan{Project: original.Target, Version: original.Version, Action: original.Action,
		Services: []string{"web"}, EngineSHA256: engine, ConfigSHA256: config}
	resolved.PlanSHA256 = composeFixtureDigest(workspaceJSON(t, resolved))
	target := func(version, digest, generation string) string {
		return `{"project":"catalog-site","version":"` + version + `","template":"static-site","runtime":"docker","loopback_port":18881,"action":"recreate","bundle_sha256":"` + digest + `","generation":"` + generation + `"`
	}
	original.Manifest = `{"target":` + target(original.Version, bundle, nextGeneration) + `},"resolved":` + workspaceJSON(t, resolved) +
		`,"instances_sha256":"` + engine + `","current_config_sha256":"` + baseSHA + `","dependencies_sha256":"` + engine +
		`","images":[{"service":"web","reference":"registry.example.test/team/python@sha256:` + baseSHA +
		`"}],"config_diff":{"baseline":"verified","current_version":"` + oldVersion + `","changes":[{"path":"/services/web/environment/SITE_TITLE","change":"changed","before":"Original","after":"Edited"}]},` +
		`"configuration_edit":{"anchor":` + target(oldVersion, baseSHA, baseGeneration) + `,"editable":true},"draft":{"title":"Edited","tuning":{}}}}`
	original.SHA256 = composeFixturePlanDigest(original)
	return original
}
