package apitest

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestNativeProjectWebLimitApproval(t *testing.T) {
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, app, actors)
	send(http.MethodPost, diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send(http.MethodPut, diagnosticsSite+"/observation", "agent", `{"sequence":1}`, 200, nil)
	plan := projectLimitFixture(t)
	var manifest struct {
		Target json.RawMessage
		Edit   struct {
			Limits delivery.ProjectResourceLimits `json:"limits"`
		} `json:"limit_edit"`
	}
	if err := json.Unmarshal([]byte(plan.Manifest), &manifest); err != nil {
		t.Fatal(err)
	}
	var descriptor delivery.ProjectReleaseDescriptor
	if err := json.Unmarshal(manifest.Target, &descriptor); err != nil {
		t.Fatal(err)
	}
	targetKey := composeFixtureDigest(strings.Join([]string{"native-project", plan.Target, plan.Version, plan.Action}, "\x00"))
	targets := workspaceJSON(t, map[string]json.RawMessage{targetKey: manifest.Target})
	const preflight = diagnosticsSite + "/project-release-preflights"
	const preflightClaim = diagnosticsSite + "/project-release-preflight-claim"
	const id = "00000000-0000-4000-8000-000000000071"
	send(http.MethodPost, preflightClaim, "agent", targets, 200, nil)
	request := map[string]any{"id": id, "profile": targetKey, "generation": descriptor.Generation}
	request["limits"] = delivery.ProjectResourceLimits{}
	send(http.MethodPost, preflight, "admin", workspaceJSON(t, request), 400, nil)
	request["limits"] = delivery.ProjectResourceLimits{MemoryMiB: descriptor.EditableLimits.MemoryMiB + 1, CPUMilli: 100}
	send(http.MethodPost, preflight, "admin", workspaceJSON(t, request), 409, nil)
	request["limits"] = manifest.Edit.Limits
	send(http.MethodPost, preflight, "viewer", workspaceJSON(t, request), 403, nil)
	send(http.MethodPost, preflight, "admin", workspaceJSON(t, request), 201, nil)
	var lease struct{ Lease string }
	send(http.MethodPost, preflightClaim, "agent", targets, 200, &lease)
	if lease.Lease == "" {
		t.Fatal("draft preflight not dispatched")
	}
	receipt := map[string]any{"lease": lease.Lease, "status": "ready", "plan": plan}
	tampered := plan
	old := workspaceJSON(t, manifest.Edit.Limits)
	modified := manifest.Edit.Limits
	modified.MemoryMiB--
	tampered.Manifest = strings.Replace(plan.Manifest, `"limits":`+old, `"limits":`+workspaceJSON(t, modified), 1)
	tampered.SHA256 = projectLimitPlanFingerprint(tampered)
	if tampered.Manifest == plan.Manifest {
		t.Fatal("test did not alter the draft")
	}
	receipt["plan"] = tampered
	send(http.MethodPut, preflight+"/"+id+"/receipt", "agent", workspaceJSON(t, receipt), 409, nil)
	receipt["plan"] = plan
	send(http.MethodPut, preflight+"/"+id+"/receipt", "agent", workspaceJSON(t, receipt), 200, nil)
	var preview localruntime.ConnectorPreflightState
	send(http.MethodGet, preflight+"/"+id, "admin", "", 200, &preview)
	if preview.Plan == nil || *preview.Plan != plan {
		t.Fatalf("preview omitted the edited configuration: %+v", preview)
	}
	send(http.MethodPost, preflight+"/"+id+"/submit", "admin", workspaceJSON(t, map[string]string{"sha256": plan.SHA256}), 201, nil)
	op := diagnosticsSite + "/operations/" + id
	review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: plan.SHA256})
	send(http.MethodPut, op+"/review", "admin", review, 403, nil)
	send(http.MethodPut, op+"/review", "reviewer", review, 200, nil)
	var work localruntime.OperationWork
	send(http.MethodPost, diagnosticsSite+"/operation-claim?mode=target", "agent", "", 200, &work)
	if work.Operation == nil || work.Operation.Plan != plan || work.Lease == "" {
		t.Fatalf("execution lost the approved draft: %+v", work)
	}
	auth := map[string]string{"lease": work.Lease, "sha256": plan.SHA256}
	send(http.MethodPost, op+"/authorize", "agent", workspaceJSON(t, auth), 200, nil)
	auth["status"], auth["state"] = "succeeded", "running"
	send(http.MethodPut, op+"/receipt", "agent", workspaceJSON(t, auth), 200, nil)
}

func projectLimitFixture(t *testing.T) localruntime.OperationPlan {
	t.Helper()
	if path := os.Getenv("CMP_TEST_PROJECT_LIMITS_PLAN"); path != "" {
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
	plan := nativeProjectWebFixtures(t)["deploy"]
	artifact, fragment := strings.Repeat("8", 64), strings.Repeat("9", 64)
	plan.Manifest = strings.Replace(plan.Manifest, `,"action":"deploy"`, `,"editable_limits":{"memory_mib":192,"cpu_milli":1000},"action":"deploy"`, 1)
	plan.Manifest = strings.TrimSuffix(plan.Manifest, "}") + `,"limit_edit":{"limits":{"memory_mib":96,"cpu_milli":450},"artifact_sha256":"` +
		artifact + `","fragment_sha256":"` + fragment + `"}}`
	plan.ArtifactSHA256 = artifact
	plan.SHA256 = projectLimitPlanFingerprint(plan)
	return plan
}

func projectLimitPlanFingerprint(plan localruntime.OperationPlan) string {
	return composeFixtureDigest(strings.Join([]string{"native-project-console-v1", plan.Target, plan.Version,
		plan.Action, plan.ArtifactSHA256, plan.BaselineSHA256, plan.Manifest}, "\x00"))
}
