package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/operations"
)

func writeRedfishChainArtifact(t *testing.T, dir, name string, data []byte) map[string]string {
	t.Helper()
	return (reclaimReleaseArchive{dir: dir}).write(t, name, data)
}

func writeRedfishChainProfile(t *testing.T, name string, data any) string {
	t.Helper()
	dir := t.TempDir()
	file := writeRedfishChainArtifact(t, dir, name, marshalReclaimReleaseJSON(t, data))
	return filepath.Join(dir, file["path"])
}

func (f *redfishChainSite) reclaimAndTransfer(t *testing.T, revision int64, recovery redfishChainRecovery) reclaimReleaseArchive {
	t.Helper()
	f.scan(t)
	match := strconv.Quote(strconv.FormatInt(revision, 10))
	const collection = "/bare-metal/reclaims"
	var reclaim operations.BareMetalReclaim
	testsupport.DecodeProjectData(t, f.request(t, http.MethodPost, collection, vSphereFixtureBearer, match, "handoff-reclaim",
		map[string]string{"account": "bmc", "region": "lab", "system_id": powerSystem, "sanitizer_id": "installer"},
		http.StatusAccepted), &reclaim)
	path := collection + "/" + reclaim.ID
	f.request(t, http.MethodPost, path+"/approval", redfishChainReviewer, "", "", map[string]string{"decision": "approve"}, http.StatusOK)
	testsupport.DecodeProjectData(t, f.request(t, http.MethodPost, path+"/claim", redfishChainInstaller, "", "",
		map[string]string{"system_id": powerSystem}, http.StatusOK), &reclaim)
	if reclaim.ClaimedAt == nil {
		t.Fatal("no reclaim claim time in the real receipt")
	}
	archive := prepareReclaimReleaseArchiveIn(t, f.dir, reclaim)
	f.scan(t)
	digest := archive.sanitization["sha256"]
	if recovery != redfishChainWithoutRecovery {
		digest = redfishEvidenceDigest("fixture initial receipt before recovery")
	}
	f.request(t, http.MethodPost, path+"/receipt", redfishChainInstaller, "", "",
		map[string]string{"system_id": powerSystem, "evidence_sha256": digest}, http.StatusOK)
	if recovery != redfishChainWithoutRecovery {
		archive = f.recoverHandoffReclaim(t, path, reclaim, recovery)
		revision = archive.receipt.OwnershipRevision
		match = strconv.Quote(strconv.FormatInt(revision, 10))
	}
	f.request(t, http.MethodPatch, "/assets/ownership", vSphereFixtureBearer, match, "",
		map[string]string{"account": "bmc", "region": "lab", "kind": "bare-metal", "asset_id": powerSystem, "target_project": "other"}, http.StatusOK)
	testsupport.DecodeProjectData(t, f.request(t, http.MethodGet, path, vSphereFixtureBearer, "", "", nil, http.StatusOK), &archive.receipt)
	if archive.receipt.Transfer == nil || archive.receipt.Transfer.TargetProject != "other" ||
		archive.receipt.Transfer.OwnershipRevision != revision+1 {
		t.Fatalf("missing linked transfer: %+v", archive.receipt)
	}
	return archive
}

func (f *redfishChainSite) recoverHandoffReclaim(t *testing.T, path string, initial operations.BareMetalReclaim, recovery redfishChainRecovery) reclaimReleaseArchive {
	t.Helper()
	if recovery == redfishChainCredentialRecovery {
		f.redfishGrant(t, "unshare")
		f.redfishGrant(t, "share")
	} else {
		f.bmc.on.Store(true)
		f.scan(t)
		f.bmc.on.Store(false)
		f.scan(t)
	}
	pitrExec(t, f.db, `UPDATE cmp_memberships SET revision=revision+1
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','installer')`)
	archive := prepareReclaimReleaseArchiveFrom(t, f.dir, initial, time.Now().UTC())
	const recoveryID = "approved-handoff-recovery"
	f.request(t, http.MethodPost, path+"/recovery", vSphereFixtureBearer, "", "",
		map[string]string{"recovery_id": recoveryID, "system_id": powerSystem,
			"isolation_sha256": archive.isolation["sha256"], "evidence_sha256": archive.sanitization["sha256"]}, http.StatusOK)
	f.scan(t)
	testsupport.DecodeProjectData(t, f.request(t, http.MethodPost, path+"/recovery/approval", redfishChainReviewer, "", "",
		map[string]string{"recovery_id": recoveryID, "decision": "approve"}, http.StatusOK), &archive.receipt)
	if archive.receipt.State != "verified" || archive.receipt.EvidenceStale || archive.receipt.Recovery == nil ||
		archive.receipt.Recovery.ID != recoveryID ||
		(archive.receipt.OwnershipRevision > initial.OwnershipRevision) != (recovery == redfishChainCredentialRecovery) {
		t.Fatalf("recovery did not verify the expected reclaim: %+v", archive.receipt)
	}
	return archive
}

type redfishChainReleasePolicy struct {
	path string
	key  ed25519.PrivateKey
}

func (f *redfishChainSite) handoffArtifacts(t *testing.T, from, until time.Time, steps [3]redfishChainStep,
	deployment operations.BareMetalDeployment, installation map[string]string, reclaim reclaimReleaseArchive,
) (redfishChainReleasePolicy, []byte) {
	t.Helper()
	const groupName = "fixture-handoff"
	innerPolicy, reclaimFiles := f.signHandoffReclaim(t, from, until, reclaim)
	var cases []map[string]any
	var records []map[string]any
	for i, name := range [...]string{"stage", "install", "shutdown"} {
		step := steps[i]
		obs := step.before.Observation
		hardware := map[string]any{"service_uuid": obs.ServiceUUID, "bios_version": obs.BIOSVersion,
			"bmc_firmware_versions": obs.BMCFirmware, "dispatch_outcome": "accepted"}
		field := [...]string{"redfish_pxe", "redfish_deployment", "redfish_power"}[i]
		before := writeRedfishChainArtifact(t, f.dir, name+"-before.json", marshalReclaimReleaseJSON(t, step.before))
		after := writeRedfishChainArtifact(t, f.dir, name+"-after.json", marshalReclaimReleaseJSON(t, step.after))
		artifact := map[string]any{"before": before, "after": after}
		if i == 1 {
			hardware["stage_case"], hardware["deployment_id"] = "stage", deployment.ID
			hardware["image_sha256"], hardware["installer_id"] = deployment.ImageSHA256, deployment.Installer
			hardware["dispatch_outcome"] = "receipt-lost"
			artifact["installation"] = installation
		}
		op := step.operation
		cases = append(cases, map[string]any{"name": name, "provider": "redfish", "account": op.Account, "region": op.Region,
			"action": op.Action, "expected_status": "succeeded", "provider_api_version": obs.RedfishVersion,
			"target": map[string]string{"asset_id": op.AssetID, "resource_kind": "bare-metal"}, field: hardware})
		record := map[string]any{"name": name, "operation_id": op.ID, "provider_api_version": obs.RedfishVersion, field: artifact,
			"failures": map[string]int{"cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0, "duplicate_effects": 0, "stale_writer_success": 0}}
		for _, role := range [...]string{"load_profile", "raw_result", "rollback"} {
			record[role] = writeRedfishChainArtifact(t, f.dir, name+"-"+role+".log", []byte("fixture "+name+" "+role))
		}
		records = append(records, record)
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	written := writeRedfishChainArtifact(t, f.dir, "handoff-policy.json", marshalReclaimReleaseJSON(t, map[string]any{
		"version": 1, "revision": redfishChainBuild, "environment": "fixture", "api_base": f.api.URL, "tenant": "tenant", "project": "project",
		"reviewer_public_key": hex.EncodeToString(pub), "from": from, "until": until, "require_api_revision": true, "require_worker_revision": true,
		"cases": cases, "redfish_handoffs": []map[string]string{{"name": groupName, "deployment_case": "install", "shutdown_case": "shutdown",
			"reclaim_id": reclaim.receipt.ID, "target_project": "other", "reclaim_policy_sha256": innerPolicy["sha256"]}},
	}))
	reclaimFiles["name"] = groupName
	selection := marshalReclaimReleaseJSON(t, map[string]any{"version": 1, "cases": records, "redfish_handoffs": []map[string]any{reclaimFiles}})
	return redfishChainReleasePolicy{path: filepath.Join(f.dir, written["path"]), key: key}, selection
}

func (f *redfishChainSite) signHandoffReclaim(t *testing.T, from, until time.Time, reclaim reclaimReleaseArchive) (map[string]string, map[string]any) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := reclaim.receipt
	approved := map[string]any{
		"version": 1, "tenant": "tenant", "project": "project", "api_base": f.api.URL, "api_revision": redfishChainBuild,
		"reviewer_public_key": hex.EncodeToString(pub), "account": r.Account, "site": r.Site, "reclaim_id": r.ID, "system_id": r.SystemID,
		"ownership_revision": r.OwnershipRevision, "target_project": "other", "from": from, "until": until,
		"disks": []map[string]string{{"id": "disk-a", "method": "fixture-approved-method"}}, "isolated_networks": []string{"tenant-net"},
	}
	if r.Recovery != nil {
		approved["recovery_id"] = r.Recovery.ID
	}
	policy := writeRedfishChainArtifact(t, f.dir, "reclaim-policy.json", marshalReclaimReleaseJSON(t, approved))
	payload := marshalReclaimReleaseJSON(t, map[string]any{"version": 1, "policy_sha256": policy["sha256"],
		"sanitization": reclaim.sanitization, "isolation": reclaim.isolation, "rollback": reclaim.rollback})
	return policy, map[string]any{"policy": policy,
		"evidence":  writeRedfishChainArtifact(t, f.dir, "reclaim-evidence.json", payload),
		"signature": writeRedfishChainArtifact(t, f.dir, "reclaim-signature", ed25519.Sign(key, payload))}
}

type redfishChainPreparedEvidence struct {
	payload   []byte
	signature string
}

func (f *redfishChainSite) prepareHandoff(t *testing.T, policy redfishChainReleasePolicy, selection []byte) redfishChainPreparedEvidence {
	t.Helper()
	var output bytes.Buffer
	args := []string{"prepare-release-evidence", "tenant", "project", "--policy", policy.path, "--artifacts", f.dir}
	if err := f.command(t, args, selection, &output); err != nil {
		t.Fatalf("could not prepare evidence through the live project API: %v", err)
	}
	signature := writeRedfishChainArtifact(t, f.dir, "handoff-signature", ed25519.Sign(policy.key, output.Bytes()))
	return redfishChainPreparedEvidence{payload: output.Bytes(), signature: filepath.Join(f.dir, signature["path"])}
}

func (f *redfishChainSite) verifyHandoff(t *testing.T, policy redfishChainReleasePolicy, evidence redfishChainPreparedEvidence,
	reclaim operations.BareMetalReclaim, wantPass bool,
) {
	t.Helper()
	var output bytes.Buffer
	args := []string{"verify-release", "tenant", "project", "--policy", policy.path, "--artifacts", f.dir, "--signature", evidence.signature}
	runErr := f.command(t, args, evidence.payload, &output)
	var report struct {
		Passed   bool `json:"passed"`
		Handoffs []struct {
			Passed       bool                                 `json:"passed"`
			ReclaimID    string                               `json:"reclaim_id"`
			Issue        string                               `json:"issue"`
			Transfer     *operations.BareMetalReclaimTransfer `json:"transfer"`
			Recovery     *operations.BareMetalHandoffRecovery `json:"recovery"`
			Measurements struct {
				Disks    int `json:"verified_disks"`
				Networks int `json:"isolated_networks"`
			} `json:"measurements"`
		} `json:"redfish_handoffs"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || len(report.Handoffs) != 1 ||
		(runErr == nil) != wantPass || report.Passed != wantPass {
		t.Fatalf("wrong release outcome: %v %v %s", runErr, err, output.String())
	}
	handoff := report.Handoffs[0]
	if !wantPass {
		if handoff.Passed || handoff.Issue != "redfish_handoff_operation_unverified" {
			t.Fatalf("handoff passed without a valid historical binding: %+v", handoff)
		}
		return
	}
	if !handoff.Passed || handoff.ReclaimID != reclaim.ID || handoff.Transfer == nil ||
		handoff.Transfer.OwnershipRevision != reclaim.Transfer.OwnershipRevision || handoff.Transfer.TargetProject != "other" ||
		handoff.Measurements.Disks != 1 || handoff.Measurements.Networks != 1 {
		t.Fatalf("wrong verified handoff: %+v", handoff)
	}
	if (handoff.Recovery != nil) != (reclaim.Recovery != nil) || handoff.Recovery != nil && (handoff.Recovery.ID != reclaim.Recovery.ID ||
		handoff.Recovery.OwnershipRevision != reclaim.OwnershipRevision || handoff.Recovery.CredentialRevision != reclaim.Recovery.CredentialRevision) {
		t.Fatalf("wrong verified recovery: %+v", handoff.Recovery)
	}
}
