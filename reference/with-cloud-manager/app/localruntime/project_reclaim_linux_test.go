package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyProjectRegistryReclaim(t *testing.T, ctx context.Context, cfg collectorConfig, project, neighbour, data string) (OperationPlan, OperationPlan) {
	t.Helper()
	find := func(cfg collectorConfig) (string, projectReleaseTarget) {
		t.Helper()
		targets, paths, err := describeProjectReleaseCatalog(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		for key, target := range targets {
			if target.Name == project && target.Action == delivery.ProjectReclaim {
				return paths[key], target
			}
		}
		t.Fatal("missing project reclamation target")
		return "", projectReleaseTarget{}
	}
	cfg.ProjectRetentionSeconds = 3600
	profile, protected := find(cfg)
	if _, err := prepareProjectReclaim(ctx, cfg, profile, protected); !errors.Is(err, ErrConflict) {
		t.Fatalf("preflight ignored retention: %v", err)
	}
	protectedPlan, err := projectReclaimPlan(protected)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ProjectRetentionSeconds = 1
	profile, target := find(cfg)
	if target.Reclaim == protected.Reclaim || target.Reclaim.Versions != 2 {
		t.Fatalf("policy was not pinned to the site and both versions: %+v", target.Reclaim)
	}
	timer := time.NewTimer(time.Until(target.Reclaim.ProtectUntil))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	p, err := prepareProjectReclaim(ctx, cfg, profile, target)
	if err != nil {
		t.Fatal(err)
	}
	op := Operation{OperationInput: OperationInput{ID: "registry-reclaim", Plan: *p}}
	deny := errors.New("authorization revoked")
	if state, sent, err := projectReleaseOperation(ctx, cfg, op, true, func(context.Context) error { return deny }); state != "" || sent || !errors.Is(err, deny) {
		t.Fatalf("reclamation authorization: %q %t %v", state, sent, err)
	}
	original, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	var changed delivery.ProjectReleaseProfile
	if err := json.Unmarshal(original, &changed); err != nil {
		t.Fatal(err)
	}
	changed.ReadinessURL = ""
	modified, err := json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	assertProjectWebOperation(t, ctx, cfg, op, true, func(context.Context) error {
		return os.WriteFile(profile, modified, 0600)
	}, "", true)
	if err := os.WriteFile(profile, original, 0600); err != nil {
		t.Fatal(err)
	}
	if state, sent, err := projectReleaseOperation(ctx, cfg, op, true, func(context.Context) error {
		return os.WriteFile(profile, append([]byte{'\n'}, original...), 0600)
	}); state != "reclaimed" || !sent || err != nil {
		t.Fatalf("a formatting change should preserve the canonical manifest: %q %t %v", state, sent, err)
	}
	var selected delivery.ProjectReleaseProfile
	if err := os.WriteFile(profile, original, 0600); err != nil {
		t.Fatal(err)
	}
	// 模拟提交后的中断，残留的完全相同登记不再占名额。
	if err := delivery.DecodeFile(profile, &selected); err != nil {
		t.Fatal(err)
	}
	paths, err := delivery.RegisteredProjectProfiles(cfg.ProjectRegistry)
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected only the neighbouring project to occupy a slot: %v %v", paths, err)
	}
	var remaining delivery.ProjectReleaseProfile
	if err := delivery.DecodeFile(paths[0], &remaining); err != nil || remaining.Name != neighbour {
		t.Fatalf("unexpected neighbouring profile: %+v %v", remaining, err)
	}
	if err := os.Remove(profile); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(cfg.ProjectRegistry, "history", filepath.Base(selected.Journal), "registry-archive.json")
	if info, err := os.Stat(index); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("protected archive index missing: %v %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(index), "retire-project.retire")); err != nil {
		t.Fatalf("operation journal was not archived: %v", err)
	}
	reservation := filepath.Join(cfg.ProjectRegistry, "history", "data-"+selected.DataIdentity)
	if body, err := os.ReadFile(reservation); err != nil || string(body) != project {
		t.Fatalf("retained data identity was not reserved: %q %v", body, err)
	}
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, "", false)
	now := time.Now()
	op.WriteAuthorizedAt = &now
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, "reclaimed", false)
	op.ID = "unrelated-reclaim"
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, "", true)
	if body, err := os.ReadFile(filepath.Join(data, "version")); err != nil || string(body) != "v1" {
		t.Fatalf("project data was changed: %q %v", body, err)
	}
	return *p, *protectedPlan
}
