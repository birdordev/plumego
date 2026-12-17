package apitest

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

const containerLifecycleSite = "/v1/tenants/tenant/projects/project/local-connectors/site"
const containerLifecyclePreflight = containerLifecycleSite + "/container-lifecycle-preflights"

func TestAcceptanceContainerLifecycleConsole(t *testing.T) {
	t.Parallel()
	for _, runtime := range []string{"docker", "podman"} {
		t.Run(runtime, func(t *testing.T) {
			t.Parallel()
			acceptanceContainerLifecycleConsole(t, runtime)
		})
	}
}

func acceptanceContainerLifecycleConsole(t *testing.T, runtime string) {
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	actors := seedWorkspaceEditActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("GET", "/readyz", "", "", 200, nil)
	send("POST", strings.TrimSuffix(containerLifecycleSite, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("PUT", containerLifecycleSite+"/observation", "agent", `{"sequence":1}`, 200, nil)

	profile := sha256.Sum256([]byte("cache\x00v1"))
	key, generation := hex.EncodeToString(profile[:]), strings.Repeat("a", 64)
	claimPath := containerLifecycleSite + "/container-lifecycle-preflight-claim"
	catalogPath := containerLifecycleSite + "/container-lifecycle-targets"
	catalog := workspaceJSON(t, map[string]any{key: map[string]any{
		"name": "cache", "version": "v1", "runtime": runtime, "container": "cache-container", "generation": generation,
		"restart_policy": localruntime.ContainerRestartPolicy{Name: "on-failure", MaxRetries: 2},
		"limits":         localruntime.ContainerResourceLimits{CPUMillis: 500, MemoryMiB: 64},
	}})
	send("POST", claimPath, "agent", strings.Replace(catalog, `"memory_mib":64`, `"memory_mib":63`, 1), 400, nil)
	send("POST", claimPath, "agent", catalog, 200, nil)
	send("GET", catalogPath, "viewer", "", 403, nil)
	var targets map[string]map[string]any
	send("GET", catalogPath, "admin", "", 200, &targets)
	if len(targets) != 1 || targets[key]["generation"] != generation || len(targets[key]) != 7 || targets[key]["limits"] == nil {
		t.Fatalf("unexpected target catalog: %+v", targets)
	}
	observation := `"observation":{"observed_at":"` + time.Now().UTC().Format(time.RFC3339Nano) + `","state":"running","hierarchy":{"cpu_quota_us":25000,"cpu_period_us":100000,"cpu_constrained":true,"memory_bytes":67108864,"memory_constrained":false}},`
	observed := strings.Replace(catalog, `"generation":`, observation+`"generation":`, 1)
	if runtime == "docker" {
		send("POST", claimPath, "agent", observed, 400, nil)
	} else {
		for _, bad := range []string{"0", "50000", "60000", "9223372036854775807"} {
			send("POST", claimPath, "agent", strings.Replace(observed, `"cpu_quota_us":25000`, `"cpu_quota_us":`+bad, 1), 400, nil)
		}
		send("POST", claimPath, "agent", observed, 200, nil)
		send("GET", catalogPath, "admin", "", 200, &targets)
		if targets[key]["observation"] == nil {
			t.Fatal("缺少上报的层级配额")
		}
		catalog = strings.Replace(observed, `"cpu_quota_us":25000`, `"cpu_quota_us":20000`, 1)
	}
	const id = "7b3aa889-1234-4000-8000-000000000001"
	body := workspaceJSON(t, map[string]string{"id": id, "profile": key, "generation": generation, "action": "restart"})
	send("POST", containerLifecyclePreflight, "viewer", body, 403, nil)
	send("POST", containerLifecyclePreflight, "admin", strings.Replace(body, "restart", "kill", 1), 400, nil)
	send("POST", containerLifecyclePreflight, "admin", body, 201, nil)
	item := containerLifecyclePreflight + "/" + id
	send("GET", item, "reviewer", "", 403, nil)
	var claim struct {
		Lease string            `json:"lease"`
		Work  map[string]string `json:"work"`
	}
	send("POST", claimPath, "agent", catalog, 200, &claim)
	if claim.Work["id"] != id || claim.Work["action"] != "restart" || claim.Lease == "" {
		t.Fatal("connector did not acquire the scoped restart preflight")
	}
	plan := lifecycleConsolePlan(generation, runtime)
	receipt := map[string]any{"lease": claim.Lease, "status": "ready", "plan": plan}
	mismatch := plan
	mismatch.Resource = "replacement"
	mismatch.SHA256 = lifecycleConsolePlanDigest(mismatch)
	receipt["plan"] = mismatch
	send("PUT", item+"/receipt", "agent", workspaceJSON(t, receipt), 409, nil)
	mismatch = plan
	mismatch.Manifest = strings.Replace(plan.Manifest, `"max_retries":2`, `"max_retries":3`, 1)
	mismatch.SHA256 = lifecycleConsolePlanDigest(mismatch)
	receipt["plan"] = mismatch
	send("PUT", item+"/receipt", "agent", workspaceJSON(t, receipt), 409, nil)
	mismatch = plan
	mismatch.Manifest = strings.Replace(plan.Manifest, `"memory_mib":64`, `"memory_mib":128`, 1)
	mismatch.SHA256 = lifecycleConsolePlanDigest(mismatch)
	receipt["plan"] = mismatch
	send("PUT", item+"/receipt", "agent", workspaceJSON(t, receipt), 409, nil)
	receipt["plan"] = plan
	send("PUT", item+"/receipt", "agent", workspaceJSON(t, receipt), 200, nil)
	send("PUT", item+"/receipt", "agent", workspaceJSON(t, receipt), 200, nil)
	var ready localruntime.ConnectorPreflightState
	send("GET", item, "admin", "", 200, &ready)
	if ready.Status != "ready" || ready.Plan == nil || *ready.Plan != plan {
		t.Fatalf("unexpected prepared plan: %+v", ready)
	}

	operations := containerLifecycleSite + "/operations"
	send("POST", operations, "admin", workspaceJSON(t, localruntime.OperationInput{ID: id, Plan: plan}), 400, nil)
	changed := strings.Replace(catalog, generation, strings.Repeat("d", 64), 1)
	submit := workspaceJSON(t, map[string]string{"sha256": plan.SHA256})
	send("POST", claimPath, "agent", changed, 200, nil)
	ready = localruntime.ConnectorPreflightState{}
	send("GET", item, "admin", "", 200, &ready)
	if ready.Status != "ineligible" || ready.Plan != nil {
		t.Fatalf("stale plan remained visible: %+v", ready)
	}
	send("POST", item+"/submit", "admin", submit, 409, nil)
	send("POST", claimPath, "agent", catalog, 200, nil)
	send("POST", item+"/submit", "admin", submit, 201, nil)
	send("POST", item+"/submit", "admin", submit, 201, nil)
	operation := operations + "/" + id
	review := workspaceJSON(t, localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"})
	send("PUT", operation+"/review", "admin", review, 403, nil)
	send("POST", claimPath, "agent", changed, 200, nil)
	send("PUT", operation+"/review", "reviewer", review, 409, nil)
	send("POST", claimPath, "agent", catalog, 200, nil)
	send("PUT", operation+"/review", "reviewer", review, 200, nil)
	var work localruntime.OperationWork
	send("POST", containerLifecycleSite+"/operation-claim?mode=target", "agent", "", 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.Plan != plan {
		t.Fatal("approved container operation was not dispatched with its catalog generation")
	}
	auth := workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": work.Lease})
	send("POST", claimPath, "agent", `{}`, 200, nil)
	send("POST", operation+"/authorize", "agent", auth, 409, nil)
	send("POST", claimPath, "agent", catalog, 200, nil)
	send("POST", operation+"/authorize", "agent", auth, 200, nil)
	result := map[string]any{"sha256": plan.SHA256, "lease": work.Lease, "status": "succeeded", "state": "running",
		"container": map[string]string{"container_id": strings.Repeat("c", 64)}}
	result["state"] = "stopped"
	send("PUT", operation+"/receipt", "agent", workspaceJSON(t, result), 409, nil)
	result["state"] = "running"
	result["container"] = map[string]string{"container_id": strings.Repeat("d", 64)}
	send("PUT", operation+"/receipt", "agent", workspaceJSON(t, result), 409, nil)
	result["container"] = map[string]string{"container_id": strings.Repeat("c", 64)}
	var succeeded localruntime.Operation
	send("PUT", operation+"/receipt", "agent", workspaceJSON(t, result), 200, &succeeded)
	if succeeded.Status != "succeeded" || succeeded.Receipt == nil || succeeded.Receipt.State != "running" || succeeded.Approver != "reviewer" {
		t.Fatalf("restart result was not linked to the approval: %+v", succeeded)
	}
}

func lifecycleConsolePlan(generation, runtime string) localruntime.OperationPlan {
	plan := localruntime.OperationPlan{Kind: "site-container-lifecycle", Target: "cache", Version: "v1", Action: "restart",
		Resource: "cache-container", ArtifactSHA256: generation, BaselineSHA256: strings.Repeat("b", 64), Generation: generation,
		Manifest: `{"runtime":"` + runtime + `","image_id":"sha256:` + strings.Repeat("e", 64) + `","dependencies_sha256":"` +
			strings.Repeat("f", 64) + `","container_id":"` + strings.Repeat("c", 64) + `","source_status":"running","restart_policy":{"name":"on-failure","max_retries":2},"limits":{"cpu_millis":500,"memory_mib":64}}`}
	plan.SHA256 = lifecycleConsolePlanDigest(plan)
	return plan
}

func lifecycleConsolePlanDigest(plan localruntime.OperationPlan) string {
	digest := sha256.Sum256([]byte(strings.Join([]string{plan.Kind, plan.Target, plan.Version, plan.Action, plan.Resource,
		plan.ArtifactSHA256, plan.BaselineSHA256, plan.Manifest, plan.Generation}, "\x00")))
	return hex.EncodeToString(digest[:])
}
