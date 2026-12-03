package cloudtest

import (
	"database/sql"
	"testing"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func checkRedfishPXE(t *testing.T, db *sql.DB, fixture *redfishPowerFixture, enable func(),
	submit func(string, string, int) operations.Operation, approve func(operations.Operation),
	wait func(operations.Operation, string) operations.Operation, armConfirmation, assertConfirmation, assertDeferred func(operations.Operation)) {
	t.Helper()
	stage, cancel := provider.StageBareMetalPXE, provider.CancelBareMetalPXE
	submit("invalid-pxe-action", "power-on-bare-metal", 400)
	submitPending := func(key, action string) operations.Operation {
		t.Helper()
		op := submit(key, action, 202)
		if op.Status != "awaiting_approval" {
			t.Fatalf("PXE operation skipped approval: %+v", op)
		}
		return op
	}
	run := func(key, action, end string) operations.Operation {
		t.Helper()
		op := submitPending(key, action)
		approve(op)
		if end == "needs_review" {
			wait(op, "observing")
			if _, err := db.ExecContext(t.Context(), "UPDATE cmp_operation_tasks SET max_attempts=2 WHERE id=$1", op.ID); err != nil {
				t.Fatal(err)
			}
		}
		return wait(op, end)
	}
	runWithCommitFault := func(key, action string) operations.Operation {
		t.Helper()
		op := submitPending(key, action)
		armConfirmation(op)
		approve(op)
		settled := wait(op, "succeeded")
		assertConfirmation(settled)
		return settled
	}
	assertLedger := func(got operations.Operation, observing string) {
		t.Helper()
		if admission := got.BareMetalPXEAdmission; admission == nil || !admission.IndependentlyApproved ||
			admission.DeploymentBoot || got.BareMetalPowerAdmission != nil ||
			admission.CurrentRemoteIdentity != "redfish:"+powerBMC+":lab" {
			t.Fatalf("wrong PXE admission: %+v", got)
		}
		var dispatch, readback, terminal int
		err := db.QueryRowContext(t.Context(), `SELECT
			count(*) FILTER (WHERE status='applying' AND power_evidence_reason='dispatch_recorded' AND power_receipt_present=false),
			count(*) FILTER (WHERE status='observing' AND power_evidence_reason=$2 AND power_receipt_present=false),
			count(*) FILTER (WHERE status='succeeded' AND power_evidence_reason='desired_boot_override_observed' AND power_receipt_present=false)
			FROM cmp_instance_operation_events WHERE operation_id=$1`, got.ID, observing).
			Scan(&dispatch, &readback, &terminal)
		wantTerminal := 0
		if got.Status == "succeeded" {
			wantTerminal = 1
		}
		if err != nil || dispatch != 1 || readback != 1 || terminal != wantTerminal {
			t.Fatalf("wrong PXE evidence for %s: dispatch=%d readback=%d terminal=%d err=%v", observing, dispatch, readback, terminal, err)
		}
	}
	if got := run("pxe-disabled", stage, "failed"); got.OutcomeReason != "bare_metal_pxe_disabled" {
		t.Fatalf("wrong disabled result: %+v", got)
	}
	enable()
	run("pxe-powered-on", stage, "failed")
	fixture.on.Store(false)
	fixture.bootMode.Store(2)
	run("pxe-existing-other", stage, "failed")
	run("pxe-cancel-other", cancel, "failed")
	fixture.bootMode.Store(0)
	fixture.weakETag.Store(true)
	run("pxe-weak-etag", stage, "failed")
	fixture.weakETag.Store(false)
	if fixture.pxeWrites.Load() != 0 {
		t.Fatal("rejected requests reached PATCH")
	}
	fixture.dropPXE.Store(true)
	got := runWithCommitFault("pxe-lost-receipt", stage)
	assertLedger(got, "submission_outcome_unknown")
	if got.OutcomeReason != "desired_boot_override_observed" || fixture.pxeWrites.Load() != 1 || fixture.bootMode.Load() != 1 {
		t.Fatalf("lost response did not converge with one write: %+v", got)
	}
	if got := submit("pxe-lost-receipt", stage, 202); got.Status != "succeeded" {
		t.Fatalf("idempotent PXE retry was not a replay: %+v", got)
	}
	assertLedger(run("pxe-already-set", stage, "succeeded"), "boot_override_already_in_state")
	if fixture.pxeWrites.Load() != 1 {
		t.Fatal("existing one-time boot override was written again")
	}
	op := submitPending("cancel-pxe", cancel)
	fixture.asyncReceipt.Store(true)
	armConfirmation(op)
	approve(op)
	assertDeferred(op)
	op = wait(op, "succeeded")
	assertConfirmation(op)
	assertLedger(op, "provider_accepted")
	if fixture.pxeWrites.Load() != 2 || fixture.bootMode.Load() != 0 || fixture.on.Load() {
		t.Fatal("cancellation changed power or did not disable the boot override")
	}
	fixture.pxeConflict.Store(true)
	assertLedger(run("pxe-etag-conflict", stage, "needs_review"), "boot_override_not_applied")
	if fixture.pxeWrites.Load() != 3 || fixture.bootMode.Load() != 0 || fixture.writes.Load() != 3 {
		t.Fatal("ETag conflict was retried or changed the server")
	}
}
