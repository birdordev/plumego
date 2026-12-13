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
	"with-cloud-manager/app/integration/testsupport"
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
	send := func(method, uri, actor string, input any, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, uri, nil)
		if input != nil {
			req = httptest.NewRequest(method, uri, strings.NewReader(workspaceJSON(t, input)))
		}
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: status=%d want=%d body=%s", method, uri, actor, w.Code, status, w.Body)
		}
		return w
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
	native, err := delivery.ParseGatewayRetirementManifest(current.Plan.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	native.Reclaim = false
	native.NativeInvocations = []string{strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)}
	native.ReclaimTreeSHA = strings.Repeat("4", 64)
	body, err := json.Marshal(native)
	if err != nil {
		t.Fatal(err)
	}
	current.Plan.Manifest = string(body)
	current.Plan.SHA256 = delivery.GatewayRetirementFingerprint(current.Plan.Target, current.Plan.Version,
		current.Plan.ArtifactSHA256, current.Plan.BaselineSHA256, current.Plan.Manifest)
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
	const queue = editConnector + "/operation-claim"
	var idle, work localruntime.OperationWork
	testsupport.DecodeProjectData(t, send("POST", queue, "agent", nil, 200), &idle)
	if idle.Mode != "idle" || idle.Operation != nil {
		t.Fatalf("protected retirement reached a worker without a lease: %+v", idle)
	}
	testsupport.DecodeProjectData(t, send("POST", queue+"?mode=target", "agent", nil, 200), &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.Plan != current.Plan || len(work.Lease) != 26 {
		t.Fatal("target worker did not claim the exact native plan")
	}
	lease := map[string]string{"sha256": current.Plan.SHA256, "lease": work.Lease}
	send("POST", path+"/"+current.ID+"/authorize", "agent", lease, 200)
	send("POST", path+"/"+current.ID+"/renew", "agent", lease, 200)
	var extended bool
	if err := db.QueryRowContext(t.Context(), `SELECT run_until > claim_until FROM cmp_local_operations WHERE operation_id=$1`, current.ID).Scan(&extended); err != nil || !extended {
		t.Fatalf("protected scope did not get a renewable execution window: %v", err)
	}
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
