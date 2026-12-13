package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectRuntimePreviewBindsSiteBaseline(t *testing.T) {
	p, profile, files := runtimeInstallFixture(t)
	plan := writeRuntimeProfile(t, p, profile, files)
	preview, err := PreviewProjectRuntimeInstall(t.Context(), profile)
	if err != nil || preview.Intent != plan || preview.PreviousState != "absent" {
		t.Fatalf("absent preview: %+v %v", preview, err)
	}
	entries, err := os.ReadDir(p.Root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("preview changed the runtime root: %v %v", entries, err)
	}
	allow := func(context.Context) error { return nil }
	receipt, wrote, err := ExecuteProjectRuntimeInstallFromPreview(t.Context(), profile, preview, true, allow)
	if err != nil || !wrote || receipt.ProjectRuntimeInstallPlan != plan {
		t.Fatalf("installation: %+v %t %v", receipt, wrote, err)
	}
	if err := os.Remove(p.Archive); err != nil {
		t.Fatal(err)
	}
	installed, err := PreviewProjectRuntimeInstall(t.Context(), profile)
	if err != nil || installed.Intent != plan || installed.PreviousState != "installed" {
		t.Fatalf("installed preview without source archive: %+v %v", installed, err)
	}
	dep := filepath.Join(filepath.Dir(receipt.Binary), "../lib/data")
	if err := os.WriteFile(dep, []byte("drift"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewProjectRuntimeInstall(t.Context(), profile); !errors.Is(err, ErrProjectRuntimeIneligible) {
		t.Fatalf("preview accepted drift: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(p.Root, p.Kind, p.Version)); err != nil {
		t.Fatal(err)
	}
	writeRuntimeProfile(t, p, profile, files)
	deny := func(context.Context) error {
		t.Error("verification tried to authorize publication at an absent destination")
		return ErrProjectRuntimeIneligible
	}
	if _, wrote, err := ExecuteProjectRuntimeInstallFromPreview(t.Context(), profile, installed, true, deny); wrote || !errors.Is(err, ErrProjectRuntimeIneligible) {
		t.Fatalf("verification published an absent runtime: %t %v", wrote, err)
	}
}
