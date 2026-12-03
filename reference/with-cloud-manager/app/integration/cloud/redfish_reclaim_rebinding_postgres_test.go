package cloudtest

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceRedfishReclaimRebindsAfterAccountGrantChanges(t *testing.T) {
	site := newRedfishChainSite(t)
	revision := strconv.Quote(strconv.FormatInt(site.readHardware(t).OwnershipRevision, 10))
	originalRevision := revision
	call := func(method, path, token string, data any, status int) *httptest.ResponseRecorder {
		t.Helper()
		return site.request(t, method, path, token, revision, "", data, status)
	}
	const collection = "/bare-metal/reclaims"
	const idempotencyKey = "rebind-reclaim"
	input := map[string]string{"account": "bmc", "region": "lab", "system_id": powerSystem, "sanitizer_id": "installer"}
	var reclaim operations.BareMetalReclaim
	testsupport.DecodeProjectData(t, site.request(t, http.MethodPost, collection, vSphereFixtureBearer, originalRevision, idempotencyKey,
		input, http.StatusAccepted), &reclaim)
	path := collection + "/" + reclaim.ID
	call(http.MethodPost, path+"/approval", redfishChainReviewer, map[string]string{"decision": "approve"}, http.StatusOK)
	call(http.MethodPost, path+"/claim", redfishChainInstaller, map[string]string{"system_id": powerSystem}, http.StatusOK)
	site.scan(t)
	initialDigest := redfishEvidenceDigest("initial-sanitization")
	call(http.MethodPost, path+"/receipt", redfishChainInstaller, map[string]string{"system_id": powerSystem, "evidence_sha256": initialDigest},
		http.StatusOK)

	transfer := map[string]string{"account": "bmc", "region": "lab", "kind": "bare-metal", "asset_id": powerSystem, "target_project": "other"}
	call(http.MethodPatch, "/assets/ownership", vSphereFixtureBearer, transfer, http.StatusConflict)
	site.assertReclaimRebindingState(t, path, "verified", initialDigest, "")
	site.redfishGrant(t, "share")
	site.scan(t)
	call(http.MethodPatch, "/assets/ownership", vSphereFixtureBearer, transfer, http.StatusPreconditionFailed)
	revision = strconv.Quote(strconv.FormatInt(site.readHardware(t).OwnershipRevision, 10))
	call(http.MethodPatch, "/assets/ownership", vSphereFixtureBearer, transfer, http.StatusConflict)

	makeRecovery := func(id string) map[string]string {
		return map[string]string{"recovery_id": id, "system_id": powerSystem,
			"isolation_sha256": redfishEvidenceDigest(id + "-isolation"), "evidence_sha256": redfishEvidenceDigest(id + "-sanitization")}
	}
	call(http.MethodPost, path+"/recovery", vSphereFixtureBearer, makeRecovery("generation-1"), http.StatusConflict)
	pitrExec(t, site.db, `UPDATE cmp_memberships SET revision=revision+1
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','installer')`)
	reused := makeRecovery("reused-active-proof")
	reused["evidence_sha256"] = initialDigest
	call(http.MethodPost, path+"/recovery", vSphereFixtureBearer, reused, http.StatusOK)
	site.scan(t)
	call(http.MethodPost, path+"/recovery/approval", redfishChainReviewer,
		map[string]string{"recovery_id": reused["recovery_id"], "decision": "approve"}, http.StatusConflict)
	call(http.MethodPost, path+"/recovery/approval", redfishChainReviewer,
		map[string]string{"recovery_id": reused["recovery_id"], "decision": "reject"}, http.StatusOK)

	for i, id := range []string{"generation-1", "generation-2"} {
		if i == 1 {
			site.redfishGrant(t, "unshare")
			site.redfishGrant(t, "share")
		}
		var stale operations.BareMetalReclaim
		testsupport.DecodeProjectData(t, call(http.MethodGet, path, vSphereFixtureBearer, nil, http.StatusOK), &stale)
		if stale.State != "verified" || !stale.CredentialStale {
			t.Fatalf("old credential generation was not marked stale: %+v", stale)
		}
		proposal := makeRecovery(id)
		call(http.MethodPost, path+"/recovery", vSphereFixtureBearer, proposal, http.StatusOK)
		call(http.MethodPost, path+"/recovery", vSphereFixtureBearer, proposal, http.StatusOK)
		review := map[string]string{"recovery_id": id, "decision": "approve"}
		call(http.MethodPost, path+"/recovery/approval", vSphereFixtureBearer, review, http.StatusForbidden)
		call(http.MethodPost, path+"/recovery/approval", redfishChainReviewer, review, http.StatusConflict)
		site.scan(t)
		call(http.MethodPost, path+"/recovery/approval", redfishChainReviewer, review, http.StatusOK)
		rebound := site.assertReclaimRebindingState(t, path, "verified", proposal["evidence_sha256"], id)
		if rebound.OwnershipRevision != site.readHardware(t).OwnershipRevision {
			t.Fatal("recovery did not rebind the account-inherited ownership revision")
		}
		revision = strconv.Quote(strconv.FormatInt(rebound.OwnershipRevision, 10))
		call(http.MethodPost, path+"/recovery", vSphereFixtureBearer, makeRecovery("current-generation"), http.StatusConflict)
	}
	var replay operations.BareMetalReclaim
	testsupport.DecodeProjectData(t, site.request(t, http.MethodPost, collection, vSphereFixtureBearer, originalRevision, idempotencyKey,
		input, http.StatusAccepted), &replay)
	if replay.ID != reclaim.ID {
		t.Fatal("rebinding lost the original reclaim idempotency key")
	}
	call(http.MethodPatch, "/assets/ownership", vSphereFixtureBearer, transfer, http.StatusOK)
	result := site.assertReclaimRebindingState(t, path, "consumed", makeRecovery("generation-2")["evidence_sha256"], "generation-2")
	if result.Transfer == nil || result.Transfer.TargetProject != "other" {
		t.Fatalf("missing handoff after two recoveries: %+v", result.Transfer)
	}
	current := collection + "/current?account=bmc&region=lab&system_id=" + powerSystem
	call(http.MethodGet, current, vSphereFixtureBearer, nil, http.StatusForbidden)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/tenants/tenant/projects/other"+current, nil)
	request.Header.Set("Authorization", "Bearer "+vSphereFixtureBearer)
	response := httptest.NewRecorder()
	site.app.ServeHTTP(response, request)
	var view operations.BareMetalReclaimView
	if response.Code != http.StatusOK {
		t.Fatalf("recipient cannot read the transferred system: HTTP %d", response.Code)
	}
	testsupport.DecodeProjectData(t, response, &view)
	if view.Reclaim != nil {
		t.Fatal("recipient received the source project's historical evidence")
	}
	var recoveries, artifacts int
	if err := site.db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_bare_metal_reclaim_recoveries WHERE reclaim_id=$1 AND state='verified'),
		(SELECT count(*) FROM cmp_bare_metal_reclaim_evidence WHERE tenant_id='tenant')`, reclaim.ID).Scan(&recoveries, &artifacts); err != nil ||
		recoveries != 2 || artifacts != 5 {
		t.Fatalf("lost older recovery audit material: %d approvals, %d artifacts, %v", recoveries, artifacts, err)
	}
}

func (f *redfishChainSite) redfishGrant(t *testing.T, action string) {
	t.Helper()
	account := f.request(t, http.MethodGet, "/cloud-accounts/bmc", vSphereFixtureBearer, "", "", nil, http.StatusOK)
	var updated identity.Account
	testsupport.DecodeProjectData(t, f.request(t, http.MethodPatch, "/cloud-accounts/bmc", vSphereFixtureBearer, account.Header().Get("ETag"), "",
		map[string]string{"action": action, "target_project": "other"}, http.StatusOK), &updated)
	f.setProfileRevision(t, updated.Revision)
}

func (f *redfishChainSite) assertReclaimRebindingState(t *testing.T, path, state, digest, recovery string) operations.BareMetalReclaim {
	t.Helper()
	var r operations.BareMetalReclaim
	testsupport.DecodeProjectData(t, f.request(t, http.MethodGet, path, vSphereFixtureBearer, "", "", nil, http.StatusOK), &r)
	if r.State != state || r.EvidenceSHA256 != digest || r.CredentialStale ||
		(recovery == "" && r.Recovery != nil) ||
		(recovery != "" && (r.Recovery == nil || r.Recovery.ID != recovery || r.Recovery.State != "verified")) {
		t.Fatalf("unexpected reclaim after rebinding: %+v", r)
	}
	return r
}

func redfishEvidenceDigest(value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}
