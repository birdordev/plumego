package cloudtest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/fleet"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func checkBareMetalDeployment(t *testing.T, db *sql.DB, fixture *redfishPowerFixture, reviewer, apiURL string, dial func([]string, string, string, any) error,
	call func(string, string, string, string, string, int) *httptest.ResponseRecorder,
	submit func(string, string, string, int) operations.Operation, approve func(operations.Operation),
	wait func(operations.Operation, string) operations.Operation, assertDeferred func(operations.Operation)) operations.BareMetalDeployment {
	t.Helper()
	const installer = "fixture-redfish-site-installer-token"
	digest := sha256.Sum256([]byte(installer))
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','installer','service','fixture','installer');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('tenant','project','installer','viewer')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_service_tokens(tenant_id,principal_id,token_hash,expires_at)
		VALUES ('tenant','installer',$1,now()+interval '10 minutes')`, digest[:]); err != nil {
		t.Fatal(err)
	}
	fixture.pxeConflict.Store(false)
	fixture.pending.Store(false)
	fixture.on.Store(false)
	fixture.bootMode.Store(0)
	// The previous test deliberately left an operation awaiting review; here it is simulated as independently confirmed failed.
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_instance_operations SET status='failed' WHERE status='needs_review' AND action='stage-bare-metal-pxe'`); err != nil {
		t.Fatal(err)
	}
	stageBoot := func(key string) (operations.Operation, operations.Operation) {
		t.Helper()
		stage := submit("/bare-metal/pxe", key+"-pxe", provider.StageBareMetalPXE, 202)
		approve(stage)
		wait(stage, "succeeded")
		return stage, submit("/bare-metal/power", key+"-boot", "power-on-bare-metal", 202)
	}
	actor := vSphereFixtureBearer
	media := []byte("approved Redfish installer integration fixture")
	mediaSum := sha256.Sum256(media)
	image, evidence := hex.EncodeToString(mediaSum[:]), strings.Repeat("b", 64)
	mediaPath := filepath.Join(t.TempDir(), "media")
	if err := os.WriteFile(mediaPath, media, 0600); err != nil {
		t.Fatal(err)
	}
	const path = "/bare-metal/deployments"
	register := func(stage, boot operations.Operation, code int) operations.BareMetalDeployment {
		t.Helper()
		w := call("project", path, actor, "POST", `{"stage_operation":"`+stage.ID+`","boot_operation":"`+boot.ID+
			`","installer_id":"installer","image_sha256":"`+image+`"}`, code)
		var d operations.BareMetalDeployment
		if code == 201 {
			testsupport.DecodeProjectData(t, w, &d)
		}
		return d
	}
	stage, boot := stageBoot("installed")
	bootPath := "/operations/" + boot.ID
	readBoot := func(token string) *operations.BareMetalDeploymentView {
		t.Helper()
		var op operations.Operation
		testsupport.DecodeProjectData(t, call("project", bootPath, token, "GET", "", 200), &op)
		return op.BareMetalDeployment
	}
	if view := readBoot(actor); view == nil || view.StageOperation != stage.ID || view.Deployment != nil {
		t.Fatalf("admin cannot discover confirmed PXE: %+v", view)
	}
	if view := readBoot(reviewer); view != nil {
		t.Fatalf("reviewer received registration candidate: %+v", view)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_instance_operations SET updated_at=updated_at-interval '3 hours' WHERE operation_id=$1`, stage.ID); err != nil {
		t.Fatal(err)
	}
	if view := readBoot(actor); view != nil {
		t.Fatalf("expired PXE shown as eligible: %+v", view)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_instance_operations SET updated_at=updated_at+interval '3 hours' WHERE operation_id=$1`, stage.ID); err != nil {
		t.Fatal(err)
	}
	d := register(stage, boot, 201)
	registration := `{"stage_operation":"` + stage.ID + `","boot_operation":"` + boot.ID +
		`","installer_id":"installer","image_sha256":"` + image + `"}`
	var replay operations.BareMetalDeployment
	err := dial([]string{"register-deployment", "tenant", "project"}, actor, registration, &replay)
	if err != nil || replay.ID != d.ID || d.State != "pending" || d.SystemID != powerSystem {
		t.Fatalf("wrong deployment registration: %+v %+v %v", d, replay, err)
	}
	base := path + "/" + d.ID
	payload := `{"system_id":"` + powerSystem + `","image_sha256":"` + image + `","result":"installed","evidence_sha256":"` + evidence + `"}`
	call("other", base, actor, "GET", "", 403)
	call("other", bootPath, actor, "GET", "", 403)
	var got operations.BareMetalDeployment
	if err := dial([]string{"get-deployment", "tenant", "project", d.ID}, actor, "", &got); err != nil || got.ID != d.ID {
		t.Fatalf("CLI deployment lookup: %+v %v", got, err)
	}
	call("project", base+"/receipt", actor, "POST", payload, 403)
	call("project", base+"/receipt", installer, "POST", payload, 409)
	if view := readBoot(reviewer); view == nil || view.Deployment == nil || view.Deployment.ID != d.ID ||
		view.Deployment.ImageSHA256 != image || view.StageOperation != "" {
		t.Fatalf("reviewer cannot verify immutable deployment: %+v", view)
	}
	decisionPath := bootPath + "/approval"
	call("project", decisionPath, reviewer, "POST", `{"decision":"approve"}`, 409)
	call("project", decisionPath, reviewer, "POST", `{"decision":"approve","deployment_id":"other"}`, 409)
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_bare_metal_deployments
		SET created_at=created_at-interval '2 hours',expires_at=created_at-interval '1 hour' WHERE deployment_id=$1`, d.ID); err != nil {
		t.Fatal(err)
	}
	approval := `{"decision":"approve","deployment_id":"` + d.ID + `"}`
	call("project", decisionPath, reviewer, "POST", approval, 409)
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_bare_metal_deployments
		SET created_at=created_at+interval '2 hours',expires_at=expires_at+interval '3 hours' WHERE deployment_id=$1`, d.ID); err != nil {
		t.Fatal(err)
	}
	var approved operations.Operation
	approveArgs := []string{"approve", "tenant", "project", boot.ID, "--decision", "approve", "--deployment-id", d.ID}
	fixture.asyncReceipt.Store(true)
	if err := dial(approveArgs, reviewer, "", &approved); err != nil || approved.ID != boot.ID {
		t.Fatalf("bound CLI approval failed: %+v %v", approved, err)
	}
	assertDeferred(boot)
	wait(boot, "succeeded")
	submit("/bare-metal/power", "deployment-lock", "shutdown-bare-metal", 409)
	call("project", base+"/receipt", installer, "POST", strings.Replace(payload, powerSystem, powerBMC, 1), 409)
	call("project", base+"/receipt", installer, "POST", strings.Replace(payload, image, evidence, 1), 409)
	plan := fleet.Plan{ID: "fleet-fixture", Tenant: "tenant", Project: "project", Site: "lab", OSID: "ubuntu", OSVersion: "24.04"}
	target := fleet.Node{Name: "server-01", SystemID: powerSystem, Account: "bmc", PXE: &fleet.PXE{
		MAC: "02:00:00:00:00:01", Disk: "/dev/disk/by-id/test-drive", ImageSHA256: image, Installer: "installer",
	}}
	c, err := fleet.NewCloud(plan, apiURL, installer, nil)
	if err != nil {
		t.Fatal(err)
	}
	station := fleet.Station{Plan: plan, Remote: installerHostFixture{}}
	confirmed, err := station.ConfirmInstallation(t.Context(), c, target, d.ID, mediaPath)
	if err != nil || confirmed.State != "installed" {
		t.Fatalf("station installation confirmation did not reach the real project ledger: %+v %v", confirmed, err)
	}
	payload = strings.Replace(payload, evidence, confirmed.EvidenceSHA256, 1)
	evidence = confirmed.EvidenceSHA256
	for i := 0; i < 2; i++ {
		var recorded operations.BareMetalDeployment
		err := dial([]string{"report-deployment", "tenant", "project", d.ID}, installer, payload, &recorded)
		if err != nil {
			t.Fatal(err)
		}
		if recorded.State != "installed" || recorded.RecordedAt == nil || recorded.EvidenceSHA256 != evidence {
			t.Fatalf("wrong installation receipt: %+v", recorded)
		}
	}
	if view := readBoot(reviewer); view == nil || view.Deployment == nil || view.Deployment.State != "installed" ||
		view.Deployment.EvidenceSHA256 != evidence {
		t.Fatalf("operation detail did not return installation receipt: %+v", view)
	}
	var published operations.BareMetalDeployment
	if err := dial([]string{"get-deployment", "tenant", "project", d.ID}, reviewer, "", &published); err != nil ||
		published.ID != d.ID || published.StageOperation != stage.ID || published.BootOperation != boot.ID ||
		published.Installer != "installer" || published.ImageSHA256 != image || published.EvidenceSHA256 != evidence ||
		published.State != "installed" || published.RecordedAt == nil {
		t.Fatalf("authoritative read did not identify the installed deployment: %+v %v", published, err)
	}
	call("other", base, reviewer, "GET", "", 403)
	if err := dial(approveArgs, reviewer, "", &approved); err != nil || approved.Status != "succeeded" {
		t.Fatalf("bound approval did not replay: %+v %v", approved, err)
	}
	call("project", base+"/receipt", installer, "POST", strings.Replace(payload, "installed", "failed", 1), 409)
	fixture.on.Store(false)
	stage, boot = stageBoot("stale-pxe")
	d = register(stage, boot, 201)
	fixture.bootMode.Store(0)
	before := fixture.writes.Load()
	call("project", "/operations/"+boot.ID+"/approval", reviewer, "POST", `{"decision":"approve","deployment_id":"`+d.ID+`"}`, 200)
	if failed := wait(boot, "failed"); failed.OutcomeReason != "bare_metal_deployment_preconditions_unconfirmed" || fixture.writes.Load() != before {
		t.Fatalf("deployment without PXE reached BMC: %+v", failed)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_memberships SET revision=revision+1
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','installer')`); err != nil {
		t.Fatal(err)
	}
	call("project", path+"/"+d.ID+"/receipt", installer, "POST", payload, 412)

	stage, boot = stageBoot("late-installer-revocation")
	d = register(stage, boot, 201)
	fixture.changeDuringRead(db, boot.ID, powerActionInfoPath, func(ctx context.Context) error {
		_, err := db.ExecContext(ctx, `UPDATE cmp_memberships SET revision=revision+1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','installer')`)
		return err
	})
	call("project", "/operations/"+boot.ID+"/approval", reviewer, "POST", `{"decision":"approve","deployment_id":"`+d.ID+`"}`, 200)
	if failed := wait(boot, "failed"); failed.OutcomeReason != "dispatch_unavailable" ||
		fixture.readHook.Load() != nil || fixture.writes.Load() != before || fixture.bootMode.Load() != 1 {
		t.Fatalf("installer revocation after dispatch record reached BMC: %+v, writes=%d", failed, fixture.writes.Load()-before)
	}
	cancelPXE := submit("/bare-metal/pxe", "cancel-after-installer-revocation", provider.CancelBareMetalPXE, 202)
	approve(cancelPXE)
	wait(cancelPXE, "succeeded")

	stage = submit("/bare-metal/pxe", "atomic-install-pxe", provider.StageBareMetalPXE, 202)
	approve(stage)
	wait(stage, "succeeded")
	var revision int64
	if err := db.QueryRowContext(t.Context(), "SELECT ownership_revision FROM cmp_instance_operations WHERE operation_id=$1", stage.ID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	body := `{"account":"bmc","region":"lab","asset_id":"` + powerSystem + `","action":"power-on-bare-metal","deployment":{"stage_operation":"` + stage.ID + `","installer_id":"installer","image_sha256":"` + image + `"}}`
	args := []string{"bare-metal-power", "tenant", "project", "--idempotency-key", "atomic-install-boot", "--if-match", strconv.FormatInt(revision, 10)}
	var atomicBoot operations.Operation
	if err := dial(args, actor, strings.Replace(body, stage.ID, "missing-stage", 1), &atomicBoot); err == nil {
		t.Fatal("boot with an invalid PXE stage was admitted")
	}
	if err := dial(args, actor, body, &atomicBoot); err != nil {
		t.Fatal(err)
	}
	bootPath = "/operations/" + atomicBoot.ID
	if view := readBoot(reviewer); view == nil || view.Deployment == nil || view.Deployment.StageOperation != stage.ID {
		t.Fatalf("atomic boot was visible without its deployment: %+v", view)
	}
	call("project", bootPath+"/approval", reviewer, "POST", `{"decision":"approve"}`, 409)
	var atomicReplay operations.Operation
	if err := dial(args, actor, body, &atomicReplay); err != nil || atomicReplay.ID != atomicBoot.ID {
		t.Fatalf("atomic admission replay mismatch: %+v %v", atomicReplay, err)
	}
	call("project", bootPath+"/approval", reviewer, "POST", `{"decision":"reject"}`, 200)
	cancelPXE = submit("/bare-metal/pxe", "cancel-after-atomic-admission", provider.CancelBareMetalPXE, 202)
	approve(cancelPXE)
	wait(cancelPXE, "succeeded")
	return published
}

type installerHostFixture struct{}

func (installerHostFixture) Run(context.Context, fleet.Node, string, []string, io.Reader) ([]byte, error) {
	return []byte("aarch64\n"), nil
}
