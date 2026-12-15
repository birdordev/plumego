package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveNativeProjectReleaseLimits(t *testing.T) {
	if os.Getenv("CMP_TEST_DISPOSABLE_PROJECT_LIMITS") != "1" {
		t.Skip("requires a disposable systemd host")
	}
	cfg, project, endpoint := makeProjectWebFixture(t)
	ctx, stop := context.WithTimeout(t.Context(), time.Minute)
	defer stop()
	profilePath := cfg.ProjectReleases[0]
	var profile delivery.ProjectReleaseProfile
	if err := delivery.DecodeFile(profilePath, &profile); err != nil {
		t.Fatal(err)
	}
	profile.WebLimits = delivery.ProjectResourceLimits{MemoryMiB: 192, CPUMilli: 1000}
	writeProjectWebJSON(t, profilePath, profile)
	prepare := func(id, version, action string, limits delivery.ProjectResourceLimits) (Operation, error) {
		t.Helper()
		targets, paths, err := describeProjectReleaseCatalog(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		key := (projectReleaseTarget{ProjectReleaseDescriptor: delivery.ProjectReleaseDescriptor{Name: project, Version: version}, Action: action}).key()
		plan, err := prepareProjectReleasePreflight(ctx, paths[key], targets[key], limits)
		if err != nil {
			return Operation{}, err
		}
		return Operation{OperationInput: OperationInput{ID: id, Plan: *plan}}, nil
	}
	mustPlan := func(id, version, action string, limits delivery.ProjectResourceLimits) Operation {
		t.Helper()
		op, err := prepare(id, version, action, limits)
		if err != nil {
			t.Fatalf("preflight %s: %v", id, err)
		}
		return op
	}
	requested := delivery.ProjectResourceLimits{MemoryMiB: 96, CPUMilli: 450}
	if _, err := prepare("over-limit", "v1", "deploy", delivery.ProjectResourceLimits{MemoryMiB: 193, CPUMilli: 450}); !errors.Is(err, ErrConflict) {
		t.Fatalf("out-of-bounds draft: %v", err)
	}
	initial := mustPlan("web-limits", "v1", "deploy", requested)
	manifest, ok := initial.Plan.projectReleaseManifest()
	if !ok || manifest.Edit == nil || manifest.Edit.Limits != requested || manifest.Edit.ArtifactSHA256 == manifest.Target.ArtifactSHA256 {
		t.Fatalf("draft not bound to the generated release: %+v", manifest)
	}
	unitName := "plumego-site-" + project + ".service"
	cgroup := filepath.Join("/sys/fs/cgroup/system.slice", unitName)
	if _, err := os.Stat(filepath.Join("/sys/fs/cgroup", "cgroup.controllers")); err != nil {
		t.Fatalf("fixture requires cgroup v2: %v", err)
	}
	deny := errors.New("web limits approval revoked")
	state, sent, err := projectReleaseOperation(ctx, cfg, initial, true, func(context.Context) error { return deny })
	if state != "" || sent || !errors.Is(err, deny) {
		t.Fatalf("revoked deployment: %q %t %v", state, sent, err)
	}
	original, err := delivery.DescribeProjectRelease(profilePath)
	if err != nil || original.EditableLimits != profile.WebLimits || original.ArtifactSHA256 != manifest.Target.ArtifactSHA256 {
		t.Fatalf("denied deployment pinned a draft: %+v %v", original, err)
	}
	allow := func(context.Context) error { return nil }
	tampered := initial
	tampered.ID = "web-limits-tampered"
	manifest.Edit.FragmentSHA256 = strings.Repeat("f", 64)
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	tampered.Plan.Manifest = string(raw)
	tampered.Plan.SHA256 = tampered.Plan.projectReleaseFingerprint()
	assertProjectWebOperation(t, ctx, cfg, tampered, true, allow, "", true)
	assertProjectWebOperation(t, ctx, cfg, initial, true, allow, "running", false)
	assertProjectWebOperation(t, ctx, cfg, initial, false, nil, "running", false)
	assertProjectWebBody(t, endpoint, "v1")
	verifyLimits := func() {
		t.Helper()
		mem, err := os.ReadFile(filepath.Join(cgroup, "memory.max"))
		if err != nil || strings.TrimSpace(string(mem)) != "100663296" {
			t.Fatalf("effective memory limit: %q %v", mem, err)
		}
		cpu, err := os.ReadFile(filepath.Join(cgroup, "cpu.max"))
		if err != nil || strings.TrimSpace(string(cpu)) != "45000 100000" {
			t.Fatalf("effective CPU limit: %q %v", cpu, err)
		}
		candidate, err := delivery.DescribeProjectRelease(profilePath)
		if err != nil || candidate.EditableLimits != (delivery.ProjectResourceLimits{}) || candidate.ArtifactSHA256 != initial.Plan.ArtifactSHA256 {
			t.Fatalf("pinned release not discovered: %+v %v", candidate, err)
		}
	}
	verifyLimits()
	if _, err := prepare("different-limits", "v1", "deploy", delivery.ProjectResourceLimits{MemoryMiB: 99, CPUMilli: 450}); !errors.Is(err, ErrConflict) {
		t.Fatalf("the approved version accepted a different draft: %v", err)
	}
	assertProjectWebOperation(t, ctx, cfg, mustPlan("web-limits-upgrade", "v2", "deploy", delivery.ProjectResourceLimits{}), true, allow, "running", false)
	assertProjectWebBody(t, endpoint, "v2")
	rollback := mustPlan("web-limits-rollback", "v1", "rollback", delivery.ProjectResourceLimits{})
	assertProjectWebOperation(t, ctx, cfg, rollback, true, allow, "running", false)
	assertProjectWebBody(t, endpoint, "v1")
	verifyLimits()
	restart := mustPlan("web-limits-restart", "v1", "restart", delivery.ProjectResourceLimits{})
	assertProjectWebOperation(t, ctx, cfg, restart, true, allow, "running", false)
	verifyLimits()
	if path := os.Getenv("CMP_TEST_PROJECT_LIMITS_PLAN"); path != "" {
		writeProjectWebJSON(t, path, initial.Plan)
	}
}
