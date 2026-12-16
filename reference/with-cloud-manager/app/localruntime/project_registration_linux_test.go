package localruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveNativeProjectRegistration(t *testing.T) {
	if os.Getenv("CMP_TEST_DISPOSABLE_PROJECT_REGISTRATION") != "1" {
		t.Skip("requires a disposable systemd host")
	}
	cfg, source, endpoint := makeProjectWebFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	cfg.ProjectRegistry = t.TempDir()
	if err := os.Chmod(cfg.ProjectRegistry, 0700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(filepath.Dir(cfg.ProjectReleases[0]), "managed")
	name := "created-" + source
	data := filepath.Join(root, name)
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	account, err := user.Lookup("daemon")
	if err != nil {
		t.Fatal(err)
	}
	uid, uidErr := strconv.Atoi(account.Uid)
	gid, gidErr := strconv.Atoi(account.Gid)
	if err := errors.Join(uidErr, gidErr); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(data, uid, gid); err != nil {
		t.Fatal(err)
	}
	unit := "plumego-site-" + name + ".service"
	unitPath := filepath.Join("/etc/systemd/system", unit)
	t.Cleanup(func() {
		if _, err := os.Lstat(unitPath); errors.Is(err, os.ErrNotExist) {
			return
		} else if err != nil {
			t.Error(err)
			return
		}
		for _, args := range [][]string{{"stop", "--", unit}, {"disable", "--", unit}} {
			if out, err := exec.Command("/usr/bin/systemctl", args...).CombinedOutput(); err != nil {
				t.Errorf("%v: %v %s", args, err, out)
			}
		}
		if err := os.Remove(unitPath); err != nil {
			t.Error(err)
		}
		if err := exec.Command("/usr/bin/systemctl", "daemon-reload").Run(); err != nil {
			t.Error(err)
		}
	})
	template := filepath.Join(t.TempDir(), "template.json")
	cfg.ProjectRegistrations = []string{template}
	setup := func(index int) projectReleaseTarget {
		t.Helper()
		writeProjectWebJSON(t, template, delivery.ProjectRegistrationTemplate{
			ReleaseProfile: cfg.ProjectReleases[index], DataRoot: root, NamePrefix: "created-", MaxStopTimeoutSeconds: 20 + index*10,
		})
		target, err := describeProjectRegistration(template, cfg.ProjectRegistry)
		if err != nil {
			t.Fatal(err)
		}
		catalog, paths, err := describeProjectReleaseCatalog(ctx, cfg)
		if err != nil || catalog[target.key()] != target || paths[target.key()] != template {
			t.Fatalf("registration catalog: %+v %v", catalog[target.key()], err)
		}
		return target
	}
	draft := delivery.ProjectRegistrationDraft{Name: name, Version: "v1", Limits: delivery.ProjectResourceLimits{MemoryMiB: 48, CPUMilli: 200}, StopTimeoutSeconds: 15}
	target := setup(0)
	bad := draft
	bad.Limits.CPUMilli = 301
	if _, err := prepareProjectRegistration(ctx, cfg, template, target, bad); !errors.Is(err, ErrConflict) {
		t.Fatalf("registration exceeded template policy: %v", err)
	}
	bad = draft
	bad.StopTimeoutSeconds = 21
	if _, err := prepareProjectRegistration(ctx, cfg, template, target, bad); !errors.Is(err, ErrConflict) {
		t.Fatalf("registration exceeded shutdown timeout policy: %v", err)
	}
	prepare := func(target projectReleaseTarget, draft delivery.ProjectRegistrationDraft) OperationPlan {
		t.Helper()
		p, err := prepareProjectRegistration(ctx, cfg, template, target, draft)
		if err != nil || !p.valid() {
			t.Fatalf("prepare registration: %+v %v", p, err)
		}
		input := projectReleasePreflightInput{ID: "00000000-0000-4000-8000-000000000071",
			Profile: target.key(), Generation: target.Generation, Draft: &draft}
		if !input.valid() || !input.matchesCatalogPlan(projectReleaseTargets{target.key(): target}, *p) {
			t.Fatal("registration plan did not match the submitted draft")
		}
		return *p
	}
	first := prepare(target, draft)
	op := Operation{OperationInput: OperationInput{ID: "register-v1", Plan: first}}
	deny := errors.New("authorization revoked")
	if state, wrote, err := projectReleaseOperation(ctx, cfg, op, true, func(context.Context) error { return deny }); state != "" || wrote || !errors.Is(err, deny) {
		t.Fatalf("revoked registration: %q %t %v", state, wrote, err)
	}
	if paths, err := delivery.RegisteredProjectProfiles(cfg.ProjectRegistry); err != nil || len(paths) != 0 {
		t.Fatalf("revoked registration wrote a version: %v %v", paths, err)
	}
	allow := func(context.Context) error { return nil }
	assertProjectWebOperation(t, ctx, cfg, op, true, allow, "registered", false)
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, "", false)
	now := time.Now()
	op.WriteAuthorizedAt = &now
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, "registered", false)
	if _, err := os.Stat(unitPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("registration modified systemd: %v", err)
	}
	if _, err := prepareProjectRegistration(ctx, cfg, template, target, draft); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected version collision: %v", err)
	}
	deploy := func(version, action, artifact, stopTimeout string) OperationPlan {
		t.Helper()
		catalog, paths, err := describeProjectReleaseCatalog(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		key := (projectReleaseTarget{ProjectReleaseDescriptor: delivery.ProjectReleaseDescriptor{Name: name, Version: version}, Action: action}).key()
		p, err := prepareProjectReleasePreflight(ctx, paths[key], catalog[key], delivery.ProjectResourceLimits{})
		if err != nil || p.ArtifactSHA256 != artifact {
			t.Fatalf("registered version did not match release preflight: %+v %v", p, err)
		}
		assertProjectWebOperation(t, ctx, cfg, Operation{OperationInput: OperationInput{ID: action + "-" + version, Plan: *p}},
			true, allow, "running", false)
		assertProjectWebBody(t, endpoint, version)
		out, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=TimeoutStopUSec", "--value", "--", unit).CombinedOutput()
		if err != nil || string(out) != stopTimeout+"\n" {
			t.Fatalf("systemd gave %q for shutdown timeout of %s: %v", out, version, err)
		}
		if body, err := os.ReadFile(filepath.Join(data, "version")); err != nil || string(body) != version {
			t.Fatalf("project could not write its data directory: %q %v", body, err)
		}
		return *p
	}
	firstDeploy := deploy("v1", "deploy", first.ArtifactSHA256, "15s")
	target = setup(1)
	draft.Version, draft.StopTimeoutSeconds = "v2", 30
	second := prepare(target, draft)
	assertProjectWebOperation(t, ctx, cfg, Operation{OperationInput: OperationInput{ID: "register-v2", Plan: second}},
		true, allow, "registered", false)
	secondDeploy := deploy("v2", "deploy", second.ArtifactSHA256, "30s")
	rollback := deploy("v1", "rollback", first.ArtifactSHA256, "15s")
	paths, err := cfg.projectReleasePaths()
	if err != nil {
		t.Fatal(err)
	}
	observations, err := delivery.InspectProjectDeployments(ctx, paths)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(observations, func(p delivery.ProjectObservation) bool { return p.Name == name })
	if index < 0 || len(observations[index].Versions) != 2 || observations[index].CurrentVersion != "v1" {
		t.Fatalf("registered versions not inventoried: %+v", observations)
	}
	retired := verifyRegisteredProjectRetirement(t, ctx, cfg, name, unit, data, target, draft)
	idle := draft
	idle.Name, idle.Version = "created-idle-"+source, "v1"
	idleData := filepath.Join(root, idle.Name)
	if err := os.Mkdir(idleData, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(idleData, uid, gid); err != nil {
		t.Fatal(err)
	}
	verifyUndeployedProjectRetirement(t, ctx, cfg, idle, prepare(target, idle))
	reclaimed, protected := verifyProjectRegistryReclaim(t, ctx, cfg, name, idle.Name, data)
	backup := verifyProjectDataBackup(t, ctx, cfg, name, data, endpoint)
	uploaded := verifyUploadedProjectRelease(t, ctx, cfg, source, endpoint, root, uid, gid)
	if path := os.Getenv("CMP_TEST_PROJECT_REGISTRATION_PLAN"); path != "" {
		writeProjectWebJSON(t, path, map[string]OperationPlan{"register": first, "deploy": firstDeploy,
			"register-v2": second, "deploy-v2": secondDeploy, "rollback": rollback, "retire": retired, "reclaim": reclaimed, "reclaim-protected": protected, "register-uploaded": uploaded, "backup-data": backup})
	}
}
