package cloudtest

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceRedfishReclaimRequiresUninterruptedOfflineEvidence(t *testing.T) {
	site := prepareRedfishChainSite(t)
	site.redfishGrant(t, "share")
	site.scan(t)
	asset := site.readHardware(t)
	match := strconv.Quote(strconv.FormatInt(asset.OwnershipRevision, 10))
	const collection = "/bare-metal/reclaims"
	const actor = vSphereFixtureBearer
	var reclaim operations.BareMetalReclaim
	testsupport.DecodeProjectData(t, site.request(t, http.MethodPost, collection, actor, match, "offline-reclaim",
		map[string]string{"account": "bmc", "region": "lab", "system_id": powerSystem, "sanitizer_id": "installer"}, http.StatusAccepted), &reclaim)
	path := collection + "/" + reclaim.ID
	site.request(t, http.MethodPost, path+"/approval", redfishChainReviewer, "", "", map[string]string{"decision": "approve"}, http.StatusOK)
	site.request(t, http.MethodPost, path+"/claim", redfishChainInstaller, "", "", map[string]string{"system_id": powerSystem}, http.StatusOK)
	site.scan(t)
	receipt := map[string]string{"system_id": powerSystem, "evidence_sha256": redfishEvidenceDigest("original cleanup")}
	site.request(t, http.MethodPost, path+"/receipt", redfishChainInstaller, "", "", receipt, http.StatusOK)

	// Observe an out-of-band boot and shutdown through the actual TLS BMC fixture.
	cyclePower := func() {
		site.bmc.on.Store(true)
		site.scan(t)
		site.bmc.on.Store(false)
		site.scan(t)
	}
	cyclePower()
	var current operations.BareMetalReclaimView
	testsupport.DecodeProjectData(t, site.request(t, http.MethodGet, collection+"/current?account=bmc&region=lab&system_id="+powerSystem,
		actor, "", "", nil, http.StatusOK), &current)
	if current.Reclaim == nil || !current.Reclaim.EvidenceStale || current.Reclaim.CredentialStale {
		t.Fatalf("unexpected reclaim after out-of-band boot: %+v", current.Reclaim)
	}
	var replay operations.BareMetalReclaim
	testsupport.DecodeProjectData(t, site.request(t, http.MethodPost, path+"/receipt", redfishChainInstaller, "", "", receipt, http.StatusOK), &replay)
	if !replay.EvidenceStale || replay.State != "verified" {
		t.Fatalf("receipt replay restored obsolete evidence: %+v", replay)
	}
	transfer := map[string]string{"account": "bmc", "region": "lab", "kind": "bare-metal", "asset_id": powerSystem, "target_project": "other"}
	site.request(t, http.MethodPatch, "/assets/ownership", actor, match, "", transfer, http.StatusConflict)

	pitrExec(t, site.db, `UPDATE cmp_memberships SET revision=revision+1
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','installer')`)
	requestRecovery := func(id string) {
		t.Helper()
		site.request(t, http.MethodPost, path+"/recovery", actor, "", "", map[string]string{"recovery_id": id, "system_id": powerSystem,
			"isolation_sha256": redfishEvidenceDigest(id + " isolation"), "evidence_sha256": redfishEvidenceDigest(id + " cleanup")}, http.StatusOK)
	}
	reviewRecovery := func(id, decision string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return site.request(t, http.MethodPost, path+"/recovery/approval", redfishChainReviewer, "", "",
			map[string]string{"recovery_id": id, "decision": decision}, status)
	}
	requestRecovery("interrupted-recovery")
	cyclePower()
	reviewRecovery("interrupted-recovery", "approve", http.StatusConflict)
	reviewRecovery("interrupted-recovery", "reject", http.StatusOK)

	requestRecovery("current-recovery")
	site.scan(t)
	var recovered operations.BareMetalReclaim
	testsupport.DecodeProjectData(t, reviewRecovery("current-recovery", "approve", http.StatusOK), &recovered)
	if recovered.EvidenceStale || recovered.CredentialStale || recovered.OwnershipRevision != asset.OwnershipRevision ||
		recovered.Recovery == nil || recovered.Recovery.CredentialRevision != asset.CredentialRevision || recovered.Recovery.State != "verified" {
		t.Fatalf("same-generation evidence recovery failed: %+v", recovered)
	}
	site.scan(t)
	site.request(t, http.MethodPatch, "/assets/ownership", actor, match, "", transfer, http.StatusOK)
}
