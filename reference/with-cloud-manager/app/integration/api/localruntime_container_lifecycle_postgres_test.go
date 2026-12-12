package apitest

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceContainerLifecycleAuthorization(t *testing.T) {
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
	send := func(method, path, actor string, value any, status int, out any) {
		t.Helper()
		raw := ""
		if value != nil {
			raw = workspaceJSON(t, value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, actor, response.Code, status, response.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, response, out)
		}
	}
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin",
		localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	hash, id := strings.Repeat("a", 64), strings.Repeat("b", 64)
	plan := localruntime.OperationPlan{Kind: "site-container-lifecycle", Target: "billing", Version: "v1", Action: "retire",
		Resource: "billing-container", ArtifactSHA256: hash, BaselineSHA256: hash,
		Manifest: "{\"runtime\":\"docker\",\"image_id\":\"sha256:" + hash + "\",\"dependencies_sha256\":\"" + hash +
			"\",\"container_id\":\"" + id + "\"}"}
	digest := sha256.Sum256([]byte(strings.Join([]string{plan.Kind, plan.Target, plan.Version, plan.Action, plan.Resource,
		plan.ArtifactSHA256, plan.BaselineSHA256, plan.Manifest}, "\x00")))
	plan.SHA256 = hex.EncodeToString(digest[:])
	input := localruntime.OperationInput{ID: "retire", Plan: plan}
	operations := editConnector + "/operations"
	send(http.MethodPost, operations, "viewer", input, 403, nil)
	tampered := input
	tampered.Plan.Resource = "replacement"
	send(http.MethodPost, operations, "admin", tampered, 400, nil)
	send(http.MethodPost, operations, "admin", input, 201, nil)

	operation := operations + "/" + input.ID
	send(http.MethodPut, operation+"/review", "reviewer", localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"}, 200, nil)
	claim := editConnector + "/operation-claim"
	var work localruntime.OperationWork
	send(http.MethodPost, claim, "agent", nil, 200, &work)
	if work.Mode != "idle" {
		t.Fatal("legacy worker acquired a container retirement")
	}
	send(http.MethodPost, claim+"?mode=target", "agent", nil, 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != input.ID || work.Lease == "" {
		t.Fatalf("managed worker claim: %q", work.Mode)
	}
	type receiptInput struct {
		localruntime.OperationReceipt
		Lease string `json:"lease"`
	}
	receipt := receiptInput{OperationReceipt: localruntime.OperationReceipt{
		SHA256: plan.SHA256, Status: "succeeded", State: "retired", Container: &localruntime.ContainerLifecycleEvidence{ContainerID: id},
	}, Lease: work.Lease}
	send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
	send(http.MethodPost, operation+"/authorize", "agent", map[string]string{"sha256": plan.SHA256, "lease": work.Lease}, 200, nil)
	receipt.Container.ContainerID = hash
	send(http.MethodPut, operation+"/receipt", "agent", receipt, 409, nil)
	receipt.Container.ContainerID = id
	var saved localruntime.Operation
	send(http.MethodPut, operation+"/receipt", "agent", receipt, 200, &saved)
	if saved.Status != "succeeded" || saved.Receipt == nil || saved.Receipt.Container == nil ||
		saved.Receipt.Container.ContainerID != id || saved.WriteAuthorizedAt == nil {
		t.Fatalf("retirement evidence not persisted: %+v", saved.Receipt)
	}
	send(http.MethodPut, operation+"/receipt", "agent", receipt, 200, nil)
}
