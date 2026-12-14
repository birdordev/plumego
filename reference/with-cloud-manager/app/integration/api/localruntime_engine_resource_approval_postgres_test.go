package apitest

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestEngineResourceApprovalAndCatalogFence(t *testing.T) {
	for _, tc := range []struct{ kind, segment, action, resource, manifest string }{
		{"site-docker-resource", "docker-resources", "create-network", "private", `{"reference":"private-fixture","internal":true}`},
		{"site-podman-resource", "podman", "pull-image", "app", `{"reference":"registry.example.test/team/app@sha256:` +
			strings.Repeat("a", 64) + `","registry":"registry.example.test"}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			testEngineResourceApprovalAndCatalogFence(t, tc.kind, tc.segment, tc.action, tc.resource, tc.manifest)
		})
	}
}

func testEngineResourceApprovalAndCatalogFence(t *testing.T, kind, segment, action, resource, manifest string) {
	t.Helper()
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
	const site = "/v1/tenants/tenant/projects/project/local-connectors/site"
	preflights := site + "/" + segment + "-preflights"
	claimPath := site + "/" + segment + "-preflight-claim"
	const id = "aa7b51d9-e00d-491c-b04c-819a65a97b82"
	item := preflights + "/" + id
	operation := site + "/operations/" + id
	send("POST", strings.TrimSuffix(site, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("PUT", site+"/observation", "agent", registryPolicyObservation, 200, nil)
	generation := strings.Repeat("b", 64)
	catalog := workspaceJSON(t, localruntime.PodmanTargets{"engine": {Generation: generation, Images: []string{"app"}, Networks: []string{"private"}}})
	send("POST", claimPath, "agent", catalog, 200, nil)
	send("GET", site+"/"+segment+"-targets", "viewer", "", 403, nil)
	send("GET", site+"/"+segment+"-targets", "admin", "", 200, nil)
	send("GET", strings.Replace(site, "/projects/project/", "/projects/other/", 1)+"/"+segment+"-targets", "admin", "", 403, nil)
	request := workspaceJSON(t, map[string]string{
		"id": id, "profile": "engine", "generation": generation, "action": action, "resource": resource,
	})
	send("POST", preflights, "viewer", request, 403, nil)
	send("POST", preflights, "admin", request, 201, nil)
	var claim struct {
		Lease string
		Work  map[string]string
	}
	send("POST", claimPath, "agent", catalog, 200, &claim)
	if claim.Lease == "" || claim.Work["resource"] != resource {
		t.Fatalf("unexpected engine preflight claim: %+v", claim.Work)
	}
	plan := localruntime.OperationPlan{Kind: kind, Target: "engine", Action: action, Resource: resource,
		ArtifactSHA256: generation, Manifest: manifest}
	plan.BaselineSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(plan.Manifest)))
	plan.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{
		plan.Kind, plan.Target, plan.ArtifactSHA256, plan.BaselineSHA256, plan.Action, plan.Resource,
	}, "\x00"))))
	mismatch := plan
	mismatch.Manifest = `{"reference":"unrelated-network","internal":true}`
	receipt := func(p localruntime.OperationPlan) string {
		return workspaceJSON(t, map[string]any{"lease": claim.Lease, "status": "ready", "plan": p})
	}
	send("PUT", item+"/receipt", "agent", receipt(mismatch), 400, nil)
	mismatch = plan
	mismatch.Resource = "unregistered"
	mismatch.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{
		mismatch.Kind, mismatch.Target, mismatch.ArtifactSHA256, mismatch.BaselineSHA256, mismatch.Action, mismatch.Resource,
	}, "\x00"))))
	send("PUT", item+"/receipt", "agent", receipt(mismatch), 409, nil)
	send("PUT", item+"/receipt", "agent", receipt(plan), 200, nil)
	send("POST", site+"/operations", "admin", workspaceJSON(t, localruntime.OperationInput{ID: id, Plan: plan}), 400, nil)
	send("POST", item+"/submit", "admin", workspaceJSON(t, map[string]string{"sha256": plan.SHA256}), 201, nil)
	review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256})
	send("PUT", operation+"/review", "admin", review, 403, nil)
	send("POST", claimPath, "agent", `{}`, 200, nil)
	send("PUT", operation+"/review", "reviewer", review, 409, nil)
	send("POST", claimPath, "agent", catalog, 200, nil)
	pull := action == "pull-image"
	if pull {
		send("PUT", site+"/registry-settings", "admin", registryPolicyChange(0, true), 200, nil)
		send("PUT", operation+"/review", "reviewer", review, 409, nil)
		send("PUT", site+"/registry-settings", "admin", registryPolicyChange(1, false), 200, nil)
	}
	send("PUT", operation+"/review", "reviewer", review, 200, nil)
	var work localruntime.OperationWork
	send("POST", site+"/operation-claim", "agent", "", 200, &work)
	if work.Mode != "idle" || work.Operation != nil {
		t.Fatal("legacy workers must not claim approved engine resource operations")
	}
	send("POST", site+"/operation-claim?mode=target", "agent", "", 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.Plan != plan {
		t.Fatal("leased worker did not receive the exact engine plan")
	}
	auth := workspaceJSON(t, map[string]string{"lease": work.Lease, "sha256": plan.SHA256})
	outcome := workspaceJSON(t, map[string]string{"lease": work.Lease, "sha256": plan.SHA256, "status": "succeeded", "state": "present"})
	send("PUT", operation+"/receipt", "agent", outcome, 409, nil)
	send("POST", claimPath, "agent", `{}`, 200, nil)
	send("POST", operation+"/authorize", "agent", auth, 409, nil)
	send("POST", claimPath, "agent", catalog, 200, nil)
	if pull {
		send("PUT", site+"/registry-settings", "admin", registryPolicyChange(2, true), 200, nil)
		send("POST", operation+"/authorize", "agent", auth, 409, nil)
		send("PUT", site+"/registry-settings", "admin", registryPolicyChange(3, false), 200, nil)
	}
	send("POST", operation+"/authorize", "agent", auth, 200, nil)
	if pull {
		send("PUT", site+"/registry-settings", "admin", registryPolicyChange(4, true), 200, nil)
		send("POST", operation+"/renew", "agent", auth, 409, nil)
	}
	send("POST", claimPath, "agent", `{}`, 200, nil)
	send("PUT", operation+"/receipt", "agent", outcome, 200, nil)
	send("PUT", operation+"/receipt", "agent", outcome, 200, nil)
}
