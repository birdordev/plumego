package apitest

import (
	"encoding/json"
	"net/http"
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

func TestAcceptanceNativeLNMPReclaimStatus(t *testing.T) {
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
	send := func(method, route, actor string, body any, code int, out any) {
		t.Helper()
		var raw string
		if body != nil {
			raw = workspaceJSON(t, body)
		}
		r := httptest.NewRequest(method, route, strings.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+tokens[actor])
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, r)
		if rec.Code != code {
			t.Fatalf("%s %s as %s: status %d want %d: %s", method, route, actor, rec.Code, code, rec.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, rec, out)
		}
	}
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	type report struct {
		Operation string `json:"operation_id"`
		delivery.NativeLNMPReclaimObservation
	}
	now := time.Now().UTC().Truncate(time.Second)
	persist := func(key, status string, protectUntil time.Time, withTree bool) report {
		t.Helper()
		m := delivery.GatewayRetirementManifest{
			Application: "example", Release: "v3", Domains: []string{"example.invalid"}, RecoveryPoint: "backup",
			RecoverySHA: strings.Repeat("a", 64), ProtectUntil: protectUntil,
			NativeInvocations: []string{strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)},
		}
		if withTree {
			m.ReclaimTreeSHA = strings.Repeat("e", 64)
		}
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		p := localruntime.OperationPlan{Kind: "site-gateway", Action: "retire", Target: "gateway", Version: key,
			Manifest: string(raw), ArtifactSHA256: strings.Repeat("f", 64), BaselineSHA256: strings.Repeat("0", 64)}
		p.SHA256 = delivery.GatewayRetirementFingerprint(p.Target, p.Version, p.ArtifactSHA256, p.BaselineSHA256, p.Manifest)
		receipt := localruntime.OperationReceipt{SHA256: p.SHA256, Status: "succeeded", State: "retired"}
		if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_local_operations
			(tenant_id,project_id,connector_id,operation_id,plan,requester,approver,status,receipt)
			VALUES ('tenant','project','site',$1,$2::jsonb,'admin','reviewer',$3,$4::jsonb)`,
			key, workspaceJSON(t, p), status, workspaceJSON(t, receipt)); err != nil {
			t.Fatal(err)
		}
		return report{Operation: key, NativeLNMPReclaimObservation: delivery.NativeLNMPReclaimObservation{
			NativeLNMPReclaimResult: delivery.NativeLNMPReclaimResult{Site: m.Application, RecoveryPoint: m.RecoveryPoint, ApprovalSHA: p.SHA256, State: "scheduled"},
			RecoverySHA:             m.RecoverySHA, TreeSHA: m.ReclaimTreeSHA, NotBefore: protectUntil,
		}}
	}
	active := persist("v1", "succeeded", now.Add(-time.Hour), true)
	future := persist("v2", "succeeded", now.Add(time.Hour), true)
	pending := persist("v3", "requested", now.Add(-time.Hour), true)
	persist("v4", "succeeded", now.Add(-time.Hour), false)
	queue := editConnector + "/native-lnmp-reclaims"
	list := func(after string, want string) {
		t.Helper()
		var out struct {
			Items []struct {
				Operation string `json:"operation_id"`
			} `json:"items"`
		}
		send(http.MethodGet, queue+after, "agent", nil, 200, &out)
		var ids []string
		for _, item := range out.Items {
			ids = append(ids, item.Operation)
		}
		if strings.Join(ids, ",") != want {
			t.Fatalf("observations requested for %v instead of %s", ids, want)
		}
	}
	read := func(key, want string, before time.Time) {
		t.Helper()
		var result struct {
			State      string     `json:"state"`
			NotBefore  time.Time  `json:"not_before"`
			ObservedAt *time.Time `json:"observed_at"`
		}
		send(http.MethodGet, editConnector+"/operations/"+key+"/native-lnmp-reclaim", "admin", nil, 200, &result)
		if result.State != want || !result.NotBefore.Equal(before) || (result.ObservedAt == nil) != (want == "unobserved") {
			t.Fatalf("unexpected reclamation status for %s: %+v", key, result)
		}
	}
	publish := func(as string, code int, items ...report) {
		t.Helper()
		send(http.MethodPut, queue, as, map[string]any{"items": items}, code, nil)
	}
	list("", "v1,v2")
	list("?after=v1", "v2")
	send(http.MethodGet, queue, "admin", nil, 403, nil)
	send(http.MethodGet, editConnector+"/operations/v4/native-lnmp-reclaim", "admin", nil, 404, nil)
	read("v1", "unobserved", active.NotBefore)
	publish("reviewer", 403, active)
	publish("agent", 409, active, pending)
	read("v1", "unobserved", active.NotBefore)
	wrong := active
	wrong.TreeSHA = strings.Repeat("1", 64)
	publish("agent", 409, wrong)
	publish("agent", 400, active, active)
	publish("agent", 200, active)
	read("v1", "scheduled", active.NotBefore)
	active.State = "reclaiming"
	publish("agent", 200, active)
	active.State = "scheduled"
	publish("agent", 200, active)
	read("v1", "reclaiming", active.NotBefore)
	active.State = "reclaimed"
	publish("agent", 200, active)
	active.State = "cancelled"
	publish("agent", 200, active)
	read("v1", "reclaimed", active.NotBefore)
	future.State = "reclaimed"
	publish("agent", 409, future)
	future.State = "cancelled"
	future.NotBefore = future.NotBefore.Add(time.Hour)
	publish("agent", 200, future)
	read("v2", "cancelled", future.NotBefore)
	list("", "")
}
