package apitest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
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
		checkComposeCatalogPreflightApproval(t, "succeeded", "running", true)
	})
	t.Run("confirmed deployment failure", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "rejected", "compose_deployment_failed", true)
	})
	t.Run("private image preparation failure", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "rejected", "compose_image_preparation_failed", true)
	})
	t.Run("legacy approval without structured readback", func(t *testing.T) {
		checkComposeCatalogPreflightApproval(t, "succeeded", "running", false)
	})
}

func checkComposeCatalogPreflightApproval(t *testing.T, terminal, state string, diff bool) {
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
	plan := composeCatalogApprovalFixture(t, state == "compose_image_preparation_failed", diff)
	key := composeFixtureDigest(strings.Join([]string{"compose-catalog-v1", plan.Target, plan.Version, plan.Action}, "\x00"))
	var manifest struct {
		Target json.RawMessage
		Pull   []string        `json:"pull_images"`
		Diff   json.RawMessage `json:"config_diff"`
	}
	if err := json.Unmarshal([]byte(plan.Manifest), &manifest); err != nil {
		t.Fatal(err)
	}
	var target struct{ Generation string }
	if err := json.Unmarshal(manifest.Target, &target); err != nil {
		t.Fatal(err)
	}
	targets := map[string]json.RawMessage{key: manifest.Target}
	const preflight = editConnector + "/compose-preflights"
	const claimURL = editConnector + "/compose-preflight-claim"
	const operations = editConnector + "/operations"
	const id = "00000000-0000-4000-8000-000000000051"
	input := map[string]string{"id": id, "profile": key, "generation": target.Generation}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", json.RawMessage(registryPolicyObservation), 200, nil)
	send("GET", editConnector+"/compose-targets", "viewer", nil, 403, nil)
	send("POST", preflight, "admin", input, 409, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	send("POST", preflight, "admin", input, 201, nil)
	send("POST", preflight, "admin", input, 201, nil)
	send("GET", preflight+"/"+id, "reviewer", nil, 403, nil)
	var claim struct {
		Work  map[string]string
		Lease string
	}
	send("POST", claimURL, "agent", targets, 200, &claim)
	if claim.Work["id"] != id || claim.Work["profile"] != key || claim.Lease == "" {
		t.Fatal("worker did not receive the version-bound preflight lease")
	}
	send("PUT", preflight+"/"+id+"/receipt", "agent",
		map[string]any{"lease": claim.Lease, "status": "ready", "plan": plan}, 200, nil)
	send("POST", operations, "admin", localruntime.OperationInput{ID: id, Plan: plan}, 400, nil)
	send("POST", preflight+"/"+id+"/submit", "admin", map[string]string{"sha256": strings.Repeat("a", 64)}, 409, nil)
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
	send("POST", operations+"/"+id+"/renew", "agent", lease, 200, nil)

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
}

func composeFixtureDigest(body string) string {
	hash := sha256.Sum256([]byte(body))
	return hex.EncodeToString(hash[:])
}

func composeCatalogApprovalFixture(t *testing.T, pulls, diff bool) localruntime.OperationPlan {
	t.Helper()
	if path := os.Getenv("CMP_TEST_COMPOSE_CATALOG_PLAN_FILE"); path != "" {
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
	resolved := localruntime.ComposePlan{Project: p.Target, Version: p.Version, Action: p.Action,
		Services: []string{"web"}, EngineSHA256: engine, ConfigSHA256: config}
	resolved.PlanSHA256 = composeFixtureDigest(workspaceJSON(t, resolved))
	target := `{"project":"catalog-site","version":"v1","template":"static-site","runtime":"docker","loopback_port":18881,"action":"install","bundle_sha256":"` +
		bundle + `","generation":"` + generation + `"}`
	p.Manifest = `{"target":` + target + `,"resolved":` + workspaceJSON(t, resolved) +
		`,"instances_sha256":"` + engine + `","dependencies_sha256":"` + engine + `","images":[{"service":"web","reference":"registry.example.test/team/python@sha256:` + bundle + `"}]`
	if pulls {
		p.Manifest += `,"pull_images":["web"]`
	}
	if diff {
		p.Manifest += `,"config_diff":{"baseline":"initial","changes":[{"path":"/services/web/image","change":"added","after":"registry.example.test/team/python@sha256:` + bundle + `"}]}`
	}
	p.Manifest += "}"
	p.SHA256 = composeFixtureDigest(strings.Join([]string{"site-compose-catalog-v1", p.Target, p.Version, p.Action, config, p.BaselineSHA256, p.Manifest}, "\x00"))
	return p
}
