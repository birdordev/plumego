package cloudtest

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func checkBareMetalReclaimRecovery(t *testing.T, db *sql.DB, reviewer, site, revision, input, claim, receipt, priorDigest, transfer string,
	dial func([]string, string, string, any) error,
	call func(string, string, string, string, string, string, string, int) *httptest.ResponseRecorder, scan, afterRotation func()) {
	t.Helper()
	apply := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	apply(`INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','bmc','other');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('tenant','other','installer','viewer'),('tenant','other','reviewer','approver')`)
	const actor = vSphereFixtureBearer
	const collection = "/bare-metal/reclaims"
	const eraseReport = "sanitization report for recovered fixture device"
	const isolationReport = "management network isolation report for recovered fixture device"
	eraseDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(eraseReport)))
	isolationDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(isolationReport)))
	current := collection + "/current?account=bmc&region=lab&system_id=" + powerSystem
	var view operations.BareMetalReclaimView
	testsupport.DecodeProjectData(t, call("other", current, actor, "GET", "", "", "", 200), &view)
	if view.Reclaim != nil {
		t.Fatalf("new owner received consumed reclaim: %+v", view.Reclaim)
	}
	var reclaim operations.BareMetalReclaim
	testsupport.DecodeProjectData(t, call("other", collection, actor, "POST", revision, "recovery-fixture", input, 202), &reclaim)
	path := collection + "/" + reclaim.ID
	post := func(suffix, token, body string, status int) {
		t.Helper()
		call("other", path+suffix, token, "POST", "", "", body, status)
	}
	proposal := func(id string) string {
		return `{"recovery_id":"` + id + `","system_id":"` + powerSystem + `","isolation_sha256":"` +
			isolationDigest + `","evidence_sha256":"` + eraseDigest + `"}`
	}
	decision := func(id, decision string) string {
		return `{"recovery_id":"` + id + `","decision":"` + decision + `"}`
	}
	post("/approval", reviewer, `{"decision":"approve"}`, 200)
	post("/claim", site, claim, 200)
	scan()
	post("/receipt", site, receipt, 409)
	post("/recovery", actor, proposal("recover-1"), 409)
	apply(`UPDATE cmp_memberships SET revision=revision+1 WHERE (tenant_id,project_id,principal_id)=('tenant','other','installer')`)
	scan()
	post("/receipt", site, receipt, 412)
	post("/recovery", site, proposal("recover-1"), 403)
	call("project", path+"/recovery", actor, "POST", "", "", proposal("recover-1"), 403)
	reused := strings.Replace(proposal("reused-proof"), eraseDigest, priorDigest, 1)
	post("/recovery", actor, reused, 200)
	scan()
	post("/recovery/approval", reviewer, decision("reused-proof", "approve"), 409)
	post("/recovery/approval", reviewer, decision("reused-proof", "reject"), 200)
	post("/recovery", actor, strings.Replace(proposal("same-file"), isolationDigest, eraseDigest, 1), 400)
	wrongRole := strings.Replace(proposal("reused-isolation"), isolationDigest, priorDigest, 1)
	post("/recovery", actor, wrongRole, 200)
	scan()
	post("/recovery/approval", reviewer, decision("reused-isolation", "approve"), 409)
	post("/recovery/approval", reviewer, decision("reused-isolation", "reject"), 200)
	post("/recovery", actor, proposal("recover-1"), 200)
	post("/recovery", actor, strings.Replace(proposal("recover-1"), eraseDigest, strings.Repeat("a", 64), 1), 409)
	post("/recovery/approval", actor, decision("recover-1", "approve"), 403)
	post("/recovery/approval", reviewer, decision("recover-1", "approve"), 409)
	apply(`UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE (tenant_id,account_id)=('tenant','bmc')`)
	afterRotation()
	post("/recovery/approval", reviewer, decision("recover-1", "approve"), 412)
	post("/recovery/approval", reviewer, decision("recover-1", "reject"), 200)
	post("/recovery/approval", reviewer, decision("recover-1", "approve"), 409)

	client := func(command, token, payload string) operations.BareMetalReclaim {
		t.Helper()
		var result operations.BareMetalReclaim
		if err := dial([]string{command, "tenant", "other", reclaim.ID}, token, payload, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	inventoryStore := inventory.NewStore(db)
	inFlight, err := inventoryStore.Claim(t.Context(), inventory.Key{Tenant: "tenant", Account: "bmc", Region: "lab", Kind: provider.BareMetal}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		r := client("recover-reclaim", actor, proposal("recover-2"))
		if r.State != "claimed" || r.Recovery == nil || r.Recovery.ID != "recover-2" || r.Recovery.State != "requested" {
			t.Fatalf("unexpected recovery proposal: %+v", r)
		}
	}
	testsupport.DecodeProjectData(t, call("other", current, reviewer, "GET", "", "", "", 200), &view)
	if view.Reclaim == nil || view.Reclaim.Recovery == nil || view.Reclaim.Recovery.ID != "recover-2" {
		t.Fatalf("reviewer cannot discover pending recovery: %+v", view.Reclaim)
	}
	if err := inventoryStore.Yield(t.Context(), inFlight); err != nil {
		t.Fatal(err)
	}
	scan()
	post("/recovery/approval", reviewer, decision("recover-2", "approve"), 409)
	scan()
	post("/receipt", site, receipt, 412)
	call("other", "/assets/ownership", actor, "PATCH", revision, "", transfer, 409)
	apply(`ALTER TABLE cmp_project_audit ADD CONSTRAINT fixture_reject_recovery CHECK (action<>'bare_metal_reclaim_recovery_verified')`)
	post("/recovery/approval", reviewer, decision("recover-2", "approve"), 503)
	r := client("get-reclaim", actor, "")
	if r.State != "claimed" || r.Recovery == nil || r.Recovery.State != "requested" {
		t.Fatalf("failed audit advanced recovery: %+v", r)
	}
	apply(`ALTER TABLE cmp_project_audit DROP CONSTRAINT fixture_reject_recovery`)
	for range 2 {
		r = client("review-reclaim-recovery", reviewer, decision("recover-2", "approve"))
		if r.State != "verified" || r.Recovery == nil || r.Recovery.State != "verified" || r.EvidenceSHA256 != eraseDigest {
			t.Fatalf("unexpected recovery decision: %+v", r)
		}
	}
	post("/claim", site, claim, 409)
	call("other", "/assets/ownership", actor, "PATCH", revision, "", transfer, 200)
	r = client("get-reclaim", actor, "")
	if r.State != "consumed" || r.Recovery == nil || r.Recovery.State != "verified" {
		t.Fatalf("lost consumed recovery evidence: %+v", r)
	}
	root := t.TempDir()
	for name, contents := range map[string]string{"erase.log": eraseReport, "isolation.log": isolationReport} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var archived struct {
		Reclaim   operations.BareMetalReclaim `json:"reclaim"`
		Isolation struct {
			SHA256 string `json:"sha256"`
		} `json:"isolation"`
	}
	verify := []string{"verify-reclaim-evidence", "tenant", "other", reclaim.ID, "--system-id", powerSystem,
		"--artifacts", root, "--evidence", "erase.log", "--isolation", "isolation.log"}
	if err := dial(verify, reviewer, "", &archived); err != nil || archived.Reclaim.ID != reclaim.ID ||
		archived.Reclaim.State != "consumed" || archived.Isolation.SHA256 != isolationDigest {
		t.Fatalf("historical recovery archive could not be verified: %+v %v", archived, err)
	}
}
