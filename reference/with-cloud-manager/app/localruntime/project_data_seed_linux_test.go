package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyProjectDataSeed(t *testing.T, ctx context.Context, cfg collectorConfig, project, endpoint string, proof delivery.ProjectDataRestoreEvidence) {
	t.Helper()
	cfg.ProjectDataBackups[0].SeedTemplate = cfg.ProjectRegistrations[0]
	profile := cfg.ProjectDataBackups[0]
	var template delivery.ProjectRegistrationTemplate
	if err := delivery.DecodeFile(profile.SeedTemplate, &template); err != nil {
		t.Fatal(err)
	}
	name := template.NamePrefix + "recovered-" + digest([]byte(project))[:12]
	targets, _, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil {
		t.Fatalf("seed catalog: %v", err)
	}
	target, err := describeProjectDataSeedTarget(ctx, cfg, profile)
	if err != nil || targets[target.key()] != target {
		t.Fatalf("seed target missing: %+v %v", target, err)
	}
	src := delivery.ProjectDataSeedSource{Operation: proof.OperationID, PlanSHA: proof.PlanSHA, TreeSHA: proof.TreeSHA}
	if _, err := prepareProjectDataSeed(ctx, cfg, profile, target, projectDataSeedInput{Project: project, Source: src}); err == nil {
		t.Fatal("seed preview allowed the old project name")
	}
	bad := src
	bad.TreeSHA = digest([]byte("different tree"))
	if _, err := prepareProjectDataSeed(ctx, cfg, profile, target, projectDataSeedInput{Project: name, Source: bad}); err == nil {
		t.Fatal("seed preview accepted a different tree")
	}
	input := projectDataSeedInput{Project: name, Source: src}
	plan, err := prepareProjectDataSeed(ctx, cfg, profile, target, input)
	if err != nil {
		t.Fatalf("seed preflight: %v", err)
	}
	op := Operation{OperationInput: OperationInput{ID: "00000000-0000-4000-8000-000000000094", Plan: *plan}}
	if pr := (projectReleasePreflightInput{ID: op.ID, Profile: target.key(), Generation: target.Generation, DataSeed: &input}); !pr.valid() || !pr.matchesCatalogPlan(targets, *plan) {
		t.Fatal("seed plan did not match preflight")
	}
	newData := filepath.Join(template.DataRoot, name)
	denied := errors.New("write authorization revoked")
	calls := 0
	state, sent, err := projectReleaseOperation(ctx, cfg, op, true, func(context.Context) error {
		calls++
		if calls == 2 {
			return denied
		}
		return nil
	})
	if state != "" || !sent || !errors.Is(err, denied) || calls != 2 {
		t.Fatalf("revoke before publish: %q %t %v", state, sent, err)
	}
	if _, err := os.Lstat(newData); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("revoked seed published data: %v", err)
	}
	now := time.Now()
	op.WriteAuthorizedAt = &now
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, projectDataSeedNotPublished, false)
	op.ID = "00000000-0000-4000-8000-000000000095"
	calls = 0
	state, sent, err = projectReleaseOperation(ctx, cfg, op, true, func(context.Context) error {
		calls++
		if calls == 2 {
			return os.Mkdir(newData, 0700)
		}
		return nil
	})
	if state != "" || !sent || !errors.Is(err, delivery.ErrProjectReleaseIneligible) || calls != 2 {
		t.Fatalf("seed overwrote a concurrent destination: %q %t %v", state, sent, err)
	}
	if entries, err := os.ReadDir(newData); err != nil || len(entries) != 0 {
		t.Fatalf("existing destination was replaced: %v %v", entries, err)
	}
	if err := os.Remove(newData); err != nil {
		t.Fatal(err)
	}
	op.ID = "00000000-0000-4000-8000-000000000096"
	allow := func(ctx context.Context) error { return ctx.Err() }
	assertProjectWebOperation(t, ctx, cfg, op, true, allow, projectDataSeeded, false)
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, projectDataSeeded, false)
	assertProjectWebOperation(t, ctx, cfg, Operation{OperationInput: OperationInput{ID: "foreign-seed", Plan: *plan}},
		true, allow, "", true)
	reg, deploy := verifySeededProjectRelease(t, ctx, cfg, profile.SeedTemplate, name, endpoint)
	if export := os.Getenv("CMP_TEST_PROJECT_DATA_SEED_FIXTURE"); export != "" {
		writeProjectWebJSON(t, export, map[string]OperationPlan{"seed-data": *plan, "register-recovered": reg, "deploy-recovered": deploy})
	}
}

func verifySeededProjectRelease(t *testing.T, ctx context.Context, cfg collectorConfig, template, name, endpoint string) (OperationPlan, OperationPlan) {
	t.Helper()
	unit := "plumego-site-" + name + ".service"
	unitPath := filepath.Join("/etc/systemd/system", unit)
	t.Cleanup(func() {
		if _, err := os.Lstat(unitPath); errors.Is(err, os.ErrNotExist) {
			return
		} else if err != nil {
			t.Error(err)
			return
		}
		if err := exec.Command("/usr/bin/systemctl", "stop", "--", unit).Run(); err != nil {
			t.Error(err)
		}
		if err := os.Remove(unitPath); err != nil {
			t.Error(err)
		}
		if err := exec.Command("/usr/bin/systemctl", "daemon-reload").Run(); err != nil {
			t.Error(err)
		}
	})
	registration, err := describeProjectRegistration(template, cfg.ProjectRegistry)
	if err != nil {
		t.Fatal(err)
	}
	draft := delivery.ProjectRegistrationDraft{Name: name, Version: "recovered", Limits: registration.Registration.Limits}
	reg, err := prepareProjectRegistration(ctx, cfg, template, registration, draft)
	if err != nil {
		t.Fatal(err)
	}
	allow := func(ctx context.Context) error { return ctx.Err() }
	assertProjectWebOperation(t, ctx, cfg, Operation{OperationInput: OperationInput{ID: "register-seeded", Plan: *reg}}, true, allow, "registered", false)
	actions, paths, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	key := (projectReleaseTarget{ProjectReleaseDescriptor: delivery.ProjectReleaseDescriptor{Name: name, Version: draft.Version}, Action: "deploy"}).key()
	deploy, err := prepareProjectReleasePreflight(ctx, paths[key], actions[key], delivery.ProjectResourceLimits{})
	if err != nil {
		t.Fatal(err)
	}
	assertProjectWebOperation(t, ctx, cfg, Operation{OperationInput: OperationInput{ID: "deploy-seeded", Plan: *deploy}}, true, allow, "running", false)
	assertProjectWebBody(t, endpoint+"/state", string([]byte{0, 1, 255, 3}))
	if caddy := os.Getenv("CMP_TEST_PROJECT_CADDY"); caddy != "" {
		verifyRestoredNativeProjectCutover(t, ctx, caddy, paths[key], unit, endpoint)
	}
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "stop", "--", unit).Run(); err != nil {
		t.Fatal(err)
	}
	return *reg, *deploy
}
