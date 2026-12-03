package cloudtest

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/operations"
)

func checkRedfishHandoffHistory(t *testing.T, db *sql.DB, deployment operations.BareMetalDeployment, reclaim string,
	call func(string, string, string, string, string, string, string, int) *httptest.ResponseRecorder) {
	t.Helper()
	const project, actor = "project", vSphereFixtureBearer
	deploymentPath := "/bare-metal/deployments/" + deployment.ID
	bootPath := "/operations/" + deployment.BootOperation
	stagePath := "/operations/" + deployment.StageOperation
	var receipt operations.BareMetalReclaim
	testsupport.DecodeProjectData(t, call(project, "/bare-metal/reclaims/"+reclaim, actor, http.MethodGet, "", "", "", 200), &receipt)
	if receipt.Transfer == nil {
		t.Fatal("historical evidence requires a linked transfer")
	}
	readBoot := func() operations.Operation {
		t.Helper()
		var op operations.Operation
		testsupport.DecodeProjectData(t, call(project, bootPath, actor, http.MethodGet, "", "", "", 200), &op)
		return op
	}
	checkVisible := func() {
		t.Helper()
		var installed operations.BareMetalDeployment
		testsupport.DecodeProjectData(t, call(project, deploymentPath, actor, http.MethodGet, "", "", "", 200), &installed)
		if installed.ID != deployment.ID || installed.BareMetalDeploymentInput != deployment.BareMetalDeploymentInput ||
			installed.State != "installed" || installed.EvidenceSHA256 != deployment.EvidenceSHA256 {
			t.Fatalf("wrong historical installation receipt: %+v", installed)
		}
		boot := readBoot()
		if boot.BareMetalDeployment == nil || boot.BareMetalDeployment.Deployment == nil || boot.BareMetalDeployment.Deployment.ID != deployment.ID {
			t.Fatalf("operation detail lost its historical installation receipt: %+v", boot.BareMetalDeployment)
		}
		var stage operations.Operation
		testsupport.DecodeProjectData(t, call(project, stagePath, actor, http.MethodGet, "", "", "", 200), &stage)
		for _, admission := range []*operations.BareMetalChangeAdmission{boot.BareMetalPowerAdmission, stage.BareMetalPXEAdmission} {
			if admission == nil || admission.CurrentRemoteIdentity != "" || admission.Handoff == nil ||
				admission.Handoff.ReclaimID != reclaim || admission.Handoff.RequestedAt.IsZero() ||
				!admission.Handoff.RequestedAt.Equal(receipt.RequestedAt) || admission.Handoff.RemoteIdentity != "redfish:"+powerBMC+":lab" {
				t.Fatalf("historical operation was not bound to the consumed reclaim: %+v", admission)
			}
		}
	}
	checkVisible()
	call("other", deploymentPath, actor, http.MethodGet, "", "", "", 403)
	call("other", bootPath, actor, http.MethodGet, "", "", "", 403)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// 模拟曾被消费但未记录交接关联的旧版本回执。
	exec(`UPDATE cmp_bare_metal_reclaims SET consumed_ownership_revision=NULL WHERE reclaim_id=$1`, reclaim)
	assertRedfishHandoffHistoryDenied(t, deployment, call)
	exec(`UPDATE cmp_bare_metal_reclaims SET consumed_ownership_revision=$2 WHERE reclaim_id=$1`, reclaim, receipt.Transfer.OwnershipRevision)
	checkVisible()
}

func assertRedfishHandoffHistoryDenied(t *testing.T, deployment operations.BareMetalDeployment,
	call func(string, string, string, string, string, string, string, int) *httptest.ResponseRecorder,
) {
	t.Helper()
	const project, actor = "project", vSphereFixtureBearer
	call(project, "/bare-metal/deployments/"+deployment.ID, actor, http.MethodGet, "", "", "", 403)
	var op operations.Operation
	testsupport.DecodeProjectData(t, call(project, "/operations/"+deployment.BootOperation, actor, http.MethodGet, "", "", "", 200), &op)
	if op.BareMetalDeployment != nil || op.BareMetalPowerAdmission == nil ||
		op.BareMetalPowerAdmission.CurrentRemoteIdentity != "" || op.BareMetalPowerAdmission.Handoff != nil {
		t.Fatalf("historical proof was exposed without a valid binding: %+v", op.BareMetalPowerAdmission)
	}
}
