package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectDataRestoreCleanup(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("isolated recovery requires a root-owned directory")
	}
	dir := t.TempDir()
	parent, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := parent.Close(); err != nil {
			t.Error(err)
		}
	})
	job := projectDataRestoreJob{plan: ProjectDataRestorePlan{Bundle: ProjectDataRestoreBundle("test")}, planSHA: sum([]byte("approved"))}
	stage := job.stageName()
	if err := parent.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := job.cleanup(t.Context(), parent); err != nil {
		t.Fatalf("empty staging directory was not reconciled: %v", err)
	}
	if err := parent.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(stage, "payload")
	if err := parent.WriteFile(file, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := job.cleanup(t.Context(), parent); err == nil {
		t.Fatal("unidentified staging data was removed")
	}
	marker := filepath.Join(stage, projectDataRestoreIntent)
	if err := parent.WriteFile(marker, []byte(sum([]byte("different plan"))), 0600); err != nil {
		t.Fatal(err)
	}
	if err := job.cleanup(t.Context(), parent); !errors.Is(err, ErrProjectReleaseIneligible) {
		t.Fatalf("another operation's staging directory was accepted: %v", err)
	}
	if body, err := parent.ReadFile(file); err != nil || string(body) != "sample" {
		t.Fatalf("ownership check modified staged data: %q %v", body, err)
	}
	if err := parent.WriteFile(marker, []byte(job.planSHA), 0600); err != nil {
		t.Fatal(err)
	}
	if err := parent.Mkdir(job.plan.Bundle, 0700); err != nil {
		t.Fatal(err)
	}
	if err := job.cleanup(t.Context(), parent); err != nil {
		t.Fatal(err)
	}
	if _, err := parent.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abandoned stage remains: %v", err)
	}
	if _, err := parent.Stat(job.plan.Bundle); err != nil {
		t.Fatalf("published bundle was changed: %v", err)
	}
}
