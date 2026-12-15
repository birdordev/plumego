package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyRegisteredProjectRetirement(t *testing.T, ctx context.Context, cfg collectorConfig, name, unit, data string,
	source projectReleaseTarget, draft delivery.ProjectRegistrationDraft,
) OperationPlan {
	t.Helper()
	archive := filepath.Join("/etc/systemd/system", ".plumego-retired-project-"+name)
	t.Cleanup(func() {
		if err := os.Remove(archive); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
	})
	command := func(ctx context.Context, action string) error {
		return exec.CommandContext(ctx, "/usr/bin/systemctl", action, "--", unit).Run()
	}
	prepare := func(version, action string) (*OperationPlan, error) {
		t.Helper()
		targets, paths, err := describeProjectReleaseCatalog(ctx, cfg)
		if err != nil {
			return nil, err
		}
		key := (projectReleaseTarget{
			ProjectReleaseDescriptor: delivery.ProjectReleaseDescriptor{Name: name, Version: version}, Action: action,
		}).key()
		return prepareProjectReleasePreflight(ctx, paths[key], targets[key], delivery.ProjectResourceLimits{})
	}
	try := func(version string) {
		t.Helper()
		if _, err := prepare(version, delivery.ProjectRetire); !errors.Is(err, ErrConflict) {
			t.Fatalf("expected retirement ineligible for %s: %v", version, err)
		}
	}
	try("v1")
	for _, action := range []string{"enable", "stop"} {
		if err := command(ctx, action); err != nil {
			t.Fatal(err)
		}
	}
	try("v1")
	if err := command(ctx, "disable"); err != nil {
		t.Fatal(err)
	}
	try("v2")
	pendingRelease, err := prepare("v2", "deploy")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := prepare("v1", delivery.ProjectRetire)
	if err != nil {
		t.Fatal(err)
	}
	op := Operation{OperationInput: OperationInput{ID: "retire-project", Plan: *plan}}
	deny := errors.New("authorization revoked")
	if state, sent, err := projectReleaseOperation(ctx, cfg, op, true, func(context.Context) error { return deny }); state != "" || sent || !errors.Is(err, deny) {
		t.Fatalf("retirement authorization: %q %t %v", state, sent, err)
	}
	assertProjectWebOperation(t, ctx, cfg, op, true, func(ctx context.Context) error { return command(ctx, "enable") }, "", true)
	if err := command(ctx, "disable"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join("/etc/systemd/system", unit))
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error { return nil }
	assertProjectWebOperation(t, ctx, cfg, op, true, allow, "retired", false)
	if after, err := os.ReadFile(archive); err != nil || string(before) != string(after) {
		t.Fatalf("archived unit differs: %v", err)
	}
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, "", false)
	now := time.Now()
	op.WriteAuthorizedAt = &now
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, "retired", false)
	assertProjectWebOperation(t, ctx, cfg, Operation{OperationInput: OperationInput{ID: "stale-deploy", Plan: *pendingRelease}}, true, allow, "", true)
	catalog, _, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range catalog {
		if entry.Name == name {
			t.Fatalf("retired project remained deployable: %+v", entry)
		}
	}
	draft.Version = "v3"
	if _, err := prepareProjectRegistration(ctx, cfg, cfg.ProjectRegistrations[0], source, draft); !errors.Is(err, ErrConflict) {
		t.Fatalf("retired name was reusable: %v", err)
	}
	paths, err := cfg.projectReleasePaths()
	if err != nil {
		t.Fatal(err)
	}
	observations, err := delivery.InspectProjectDeployments(ctx, paths)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(observations, func(p delivery.ProjectObservation) bool { return p.Name == name })
	if index < 0 || observations[index].State != "retired" || len(observations[index].Versions) != 2 {
		t.Fatalf("expected retired project with preserved versions: %+v", observations)
	}
	if saved, err := os.ReadFile(filepath.Join(data, "version")); err != nil || string(saved) != "v1" {
		t.Fatalf("project data was altered: %q %v", saved, err)
	}
	return *plan
}

func verifyUndeployedProjectRetirement(t *testing.T, ctx context.Context, cfg collectorConfig, draft delivery.ProjectRegistrationDraft, registration OperationPlan) {
	t.Helper()
	archive := filepath.Join("/etc/systemd/system", ".plumego-retired-project-"+draft.Name)
	t.Cleanup(func() {
		if err := os.Remove(archive); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
	})
	allow := func(context.Context) error { return nil }
	assertProjectWebOperation(t, ctx, cfg, Operation{OperationInput: OperationInput{ID: "register-idle", Plan: registration}},
		true, allow, "registered", false)
	catalog, paths, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	key := (projectReleaseTarget{
		ProjectReleaseDescriptor: delivery.ProjectReleaseDescriptor{Name: draft.Name, Version: draft.Version}, Action: delivery.ProjectRetire,
	}).key()
	p, err := prepareProjectReleasePreflight(ctx, paths[key], catalog[key], delivery.ProjectResourceLimits{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	op := Operation{OperationInput: OperationInput{ID: "retire-idle", Plan: *p}, WriteAuthorizedAt: &now}
	assertProjectWebOperation(t, ctx, cfg, op, true, allow, "retired", false)
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, "retired", false)
	op.ID = "retire-unrelated-attempt"
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, "", false)
}
