package localruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLivePVCRecovery(t *testing.T) {
	profile, mount := os.Getenv("PLUMEGO_PVC_RECOVERY_PROFILE"), os.Getenv("PLUMEGO_PVC_RECOVERY_MOUNT")
	if profile == "" || mount == "" {
		t.Skip("set PLUMEGO_PVC_RECOVERY_PROFILE and PLUMEGO_PVC_RECOVERY_MOUNT inside the transfer pod")
	}
	ctx := t.Context()
	plan, err := PlanPVCRecovery(ctx, profile)
	if err != nil || !plan.valid() || !plan.renewable() {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	var consoleProfile delivery.PVCFileProfile
	if target, err := delivery.DescribePVCRecoveryTarget(profile); err != nil {
		t.Fatal(err)
	} else if target != nil {
		work := pvcRecoveryPreflightInput{ID: "00000000-0000-4000-8000-000000000049", Profile: target.ConsoleKey(), Generation: target.Generation}
		preflight, err := preparePVCRecoveryPreflight(ctx, work, profile)
		if err != nil || !work.matchesCatalogPlan(pvcRecoveryTargets{work.Profile: *target}, *preflight) {
			t.Fatalf("browser preflight did not bind the catalog target: %v", err)
		}
		plan = *preflight
		fixturePath, err := filepath.EvalSymlinks(profile)
		if err != nil {
			t.Fatal(err)
		}
		if err := delivery.DecodeFile(fixturePath, &consoleProfile); err != nil {
			t.Fatal(err)
		}
		changed := consoleProfile
		differentClaim := *changed.Target
		changed.Target = &differentClaim
		changed.Target.UID = "different-volume"
		wrong := filepath.Join(t.TempDir(), "mismatched.json")
		retirementFixtureJSON(t, wrong, changed)
		if _, err := delivery.PlanConsolePVCRecovery(ctx, wrong); err == nil {
			t.Fatal("preflight accepted an incorrect target UID")
		}
		profile = filepath.Join(t.TempDir(), "restore.json")
		retirementFixtureJSON(t, profile, consoleProfile)
	}
	cfg := collectorConfig{PVCRecoveries: []string{profile}}
	now := time.Now().UTC()
	op := Operation{OperationInput: OperationInput{ID: "pvc-drill", Plan: plan}, WriteAuthorizedAt: &now}
	destination := filepath.Join(mount, plan.Resource)
	deny := func(context.Context) error { return errors.New("approval revoked") }
	if state, dispatched, report, err := pvcRecoveryOperation(ctx, cfg, op, true, deny); state != "" || dispatched || report != nil || err == nil {
		t.Fatal("denied request was dispatched")
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("target changed before approval: %v", err)
	}
	var calls int
	revoke := func(context.Context) error {
		calls++
		if calls == 1 {
			return nil
		}
		return deny(ctx)
	}
	if state, dispatched, report, err := pvcRecoveryOperation(ctx, cfg, op, true, revoke); state != "" || !dispatched || report != nil || calls != 2 || err == nil {
		t.Fatalf("revoked final publication: %q %v %d", state, dispatched, calls)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("target changed after revocation: %v", err)
	}
	if consoleProfile.ConsoleRecovery {
		calls := 0
		optOut := func(context.Context) error {
			calls++
			if calls == 2 {
				disabled := consoleProfile
				disabled.ConsoleRecovery = false
				retirementFixtureJSON(t, profile, disabled)
			}
			return nil
		}
		state, dispatched, report, err := pvcRecoveryOperation(ctx, cfg, op, true, optOut)
		if state != "" || !dispatched || report != nil || err == nil || calls != 2 {
			t.Fatalf("disabled profile did not block final publication: %s %t %+v %v", state, dispatched, report, err)
		}
		if _, err := os.Lstat(destination); !os.IsNotExist(err) {
			t.Fatalf("destination changed after disabling the profile: %v", err)
		}
		retirementFixtureJSON(t, profile, consoleProfile)
	}
	summary, ok := plan.pvcRecoveryPlan()
	if !ok {
		t.Fatal("invalid recovery plan")
	}
	calls = 0
	var sampleChanged bool
	mutateDuringAuthorization := func(context.Context) error {
		calls++
		if calls != 2 {
			return nil
		}
		stages, err := filepath.Glob(filepath.Join(mount, ".pvc-recovery-*"))
		if err != nil || len(stages) != 1 {
			return errors.New("expected exactly one test recovery staging directory")
		}
		err = os.WriteFile(filepath.Join(stages[0], "data", filepath.FromSlash(summary.Sample)), []byte("changed during authorization"), 0600)
		sampleChanged = err == nil
		return err
	}
	if state, dispatched, report, err := pvcRecoveryOperation(ctx, cfg, op, true, mutateDuringAuthorization); state != "" || !dispatched || report != nil || calls != 2 || err == nil || !sampleChanged {
		t.Fatalf("staged sample drift: %q %t %+v calls=%d changed=%t err=%v", state, dispatched, report, calls, sampleChanged, err)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed recovery left a destination: %v", err)
	}
	if stages, err := filepath.Glob(filepath.Join(mount, ".pvc-recovery-*")); err != nil || len(stages) != 0 {
		t.Fatalf("failed recovery left staged files: %v %v", stages, err)
	}
	var grantedAt time.Time
	authorize := func(context.Context) error {
		grantedAt = time.Now().UTC()
		return nil
	}
	state, dispatched, report, err := pvcRecoveryOperation(ctx, cfg, op, true, authorize)
	if state != "restored" || !dispatched || report == nil || !report.ObjectivesMet || report.ReadBackAt.Before(grantedAt) || err != nil {
		t.Fatalf("recovery: %q %v %+v %v", state, dispatched, report, err)
	}
	state, dispatched, observed, err := pvcRecoveryOperation(ctx, cfg, op, false, deny)
	if state != "restored" || dispatched || observed == nil || *observed != *report || err != nil {
		t.Fatalf("read-only reconciliation: %q %v %+v %v", state, dispatched, observed, err)
	}
	if state, dispatched, report, err := pvcRecoveryOperation(ctx, cfg, op, true, authorize); state != "" || dispatched || report != nil || err == nil {
		t.Fatal("same request overwrote the destination")
	}
	if _, _, err := delivery.ExecutePVCRecovery(ctx, profile, "another-operation", plan.SHA256, summary, false, nil); err == nil {
		t.Fatal("another operation reused the receipt")
	}
	if err := os.WriteFile(filepath.Join(destination, "data", summary.Sample), []byte("mutated"), 0600); err != nil {
		t.Fatal(err)
	}
	if state, dispatched, report, err := pvcRecoveryOperation(ctx, cfg, op, false, deny); state != "" || dispatched || report != nil || err == nil {
		t.Fatal("reconciliation accepted a mutated sample")
	}
}
