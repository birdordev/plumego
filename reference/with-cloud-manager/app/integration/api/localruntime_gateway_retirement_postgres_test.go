package apitest

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestProtectedGatewayRetirementApproval(t *testing.T) {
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
	send := func(method, uri, actor string, input any, status int) {
		t.Helper()
		req := httptest.NewRequest(method, uri, strings.NewReader(workspaceJSON(t, input)))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: status=%d want=%d body=%s", method, uri, actor, w.Code, status, w.Body)
		}
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201)
	now := time.Now().UTC().Truncate(time.Second)
	operation := func(id string, until time.Time, domains []string) localruntime.OperationInput {
		t.Helper()
		body, err := json.Marshal(delivery.GatewayRetirementManifest{Application: "website", Release: "v1",
			Domains: domains, RecoveryPoint: "before-retirement", RecoverySHA: strings.Repeat("a", 64),
			ProtectUntil: until, Reclaim: true})
		if err != nil {
			t.Fatal(err)
		}
		plan := localruntime.OperationPlan{Kind: "site-gateway", Action: "retire", Target: "gateway", Version: id,
			ArtifactSHA256: strings.Repeat("b", 64), BaselineSHA256: strings.Repeat("c", 64), Manifest: string(body)}
		plan.SHA256 = delivery.GatewayRetirementFingerprint(plan.Target, plan.Version, plan.ArtifactSHA256, plan.BaselineSHA256, plan.Manifest)
		return localruntime.OperationInput{ID: id, Plan: plan}
	}
	const path = editConnector + "/operations"
	current := operation("current", now.Add(24*time.Hour), []string{"site.example.test"})
	tampered := current
	tampered.Plan.Manifest = strings.ReplaceAll(tampered.Plan.Manifest, "site.example.test", "other.example.test")
	send("POST", path, "admin", tampered, 400)
	tampered = current
	tampered.Plan.Version = "unapproved-version"
	send("POST", path, "admin", tampered, 400)
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_memberships SET role='operator',revision=revision+1
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','viewer')`); err != nil {
		t.Fatal(err)
	}
	send("POST", path, "viewer", current, 403)
	send("POST", path, "admin", current, 201)
	review := localruntime.OperationReview{Action: "approve", SHA256: current.Plan.SHA256}
	send("PUT", path+"/"+current.ID+"/review", "admin", review, 403)
	send("PUT", path+"/"+current.ID+"/review", "reviewer", review, 200)
	expired := operation("expired", now.Add(-24*time.Hour), []string{"site.example.test"})
	send("POST", path, "admin", expired, 201)
	review.SHA256 = expired.Plan.SHA256
	send("PUT", path+"/"+expired.ID+"/review", "reviewer", review, 409)
	var domains []string
	for i := range 24 {
		domains = append(domains, fmt.Sprintf("%02d%s.%s.%s.example.test", i, strings.Repeat("a", 60), strings.Repeat("b", 63), strings.Repeat("c", 63)))
	}
	wide := operation("multi-domain", now.Add(24*time.Hour), domains)
	if len(workspaceJSON(t, wide)) <= 4096 {
		t.Fatal("multi-domain plan did not exceed the small operation body limit")
	}
	send("POST", path, "admin", wide, 201)
}
