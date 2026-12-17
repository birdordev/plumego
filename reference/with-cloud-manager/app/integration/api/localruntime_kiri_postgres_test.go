package apitest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceKiriSessionApproval(t *testing.T) {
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
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	plan := localruntime.OperationPlan{Kind: "site-kiri", Target: "shell", Action: "terminal", Version: "v1", Manifest: "18701", Size: 60, Resource: "kiri-web", ArtifactSHA256: strings.Repeat("b", 64), BaselineSHA256: strings.Repeat("c", 64)}
	b, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(b)
	plan.SHA256 = hex.EncodeToString(hash[:])
	input := localruntime.OperationInput{ID: "kiri-session", Plan: plan}
	body := workspaceJSON(t, input)
	path := editConnector + "/operations"
	send("POST", path, "viewer", body, 403, nil)
	send("POST", path, "admin", strings.Replace(body, "18701", "18702", 1), 400, nil)
	send("POST", path, "admin", body, 201, nil)
	path += "/" + input.ID
	claim := editConnector + "/operation-claim"
	var work localruntime.OperationWork
	send("POST", claim+"?mode=target", "agent", "", 200, &work)
	if work.Mode != "idle" {
		t.Fatal("unapproved session claimed")
	}
	send("PUT", path+"/review", "reviewer", workspaceJSON(t, localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"}), 200, nil)
	send("POST", claim, "agent", "", 200, &work)
	if work.Mode != "idle" {
		t.Fatal("legacy agent claimed session")
	}
	send("POST", claim+"?mode=target", "agent", "", 200, &work)
	if work.Mode != "execute" || work.Lease == "" || work.Operation == nil || work.Operation.Plan != plan {
		t.Fatal("incorrect session claim")
	}
	send("POST", path+"/authorize", "agent", workspaceJSON(t, map[string]string{"sha256": plan.SHA256}), 409, nil)
	authorization := workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": work.Lease})
	send("POST", path+"/authorize", "agent", authorization, 200, nil)
	send("POST", path+"/renew", "agent", authorization, 200, nil)
	result := workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": work.Lease, "state": "closed", "status": "succeeded"})
	var saved localruntime.Operation
	send("PUT", path+"/receipt", "agent", result, 200, &saved)
	if saved.Status != "succeeded" || saved.Receipt == nil || saved.Receipt.State != "closed" || saved.WriteAuthorizedAt == nil {
		t.Fatal("missing Kiri session evidence")
	}
}
