package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectDataReclaimResume(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("reclamation requires a root-owned quarantine")
	}
	root := t.TempDir()
	for _, name := range []string{"application", "journal", "repository", "neighbour"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "application", "data"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	parent, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := parent.Close(); err != nil {
			t.Error(err)
		}
	})
	journal, err := parent.OpenRoot("journal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := journal.Close(); err != nil {
			t.Error(err)
		}
	})
	repo, err := openRecoveryRepository(t.Context(), filepath.Join(root, "repository"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := repo.closeChecked(); err != nil {
			t.Error(err)
		}
	})
	id := projectDataIdentity(filepath.Join(root, "application"))
	tree, err := nativeReclaimContents(t.Context(), parent, "application")
	if err != nil {
		t.Fatal(err)
	}
	digest := sum([]byte("approved plan"))
	s := projectDataReclaimSession{repo: repo, journal: journal, parent: parent, active: "application", quarantine: ".quarantine", markerSHA: digest, verifyRetired: func(context.Context) error { return nil },
		plan: ProjectDataReclaimPlan{DirectorySHA: id, TreeSHA: sum([]byte(id + "\x00" + tree)), SHA256: digest,
			Snapshot: ProjectDataBackupEvidence{ID: ProjectDataSnapshotID("test"), ManifestSHA256: digest, PayloadSHA256: digest, Bytes: 1}}}
	if err := publishProtectedMarker(journal, projectDataReclaimApproval, digest); err != nil {
		t.Fatal(err)
	}
	if err := s.apply(t.Context(), projectDataReclaimRequest{resume: true}); !errors.Is(err, ErrProjectDataReclaimNotStarted) {
		t.Fatalf("observe did not recognize the untouched directory: %v", err)
	}
	if _, err := journal.Lstat(projectDataReclaimApproval); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unused authorization was not cleared: %v", err)
	}
	detached := filepath.Join(s.quarantine, "data")
	if err := s.detach(t.Context(), detached, func(ctx context.Context) error { return ctx.Err() }); err != nil {
		t.Fatal(err)
	}
	// 模拟上一次执行在移动目录后中断，未能返回回执。
	if err := s.verifyTree(t.Context(), detached); err != nil {
		t.Fatal(err)
	}
	if err := s.repo.requireProjectDataPin(s.plan.Snapshot); err != nil {
		t.Fatal(err)
	}
	if err := s.syncDetach(); err != nil {
		t.Fatal(err)
	}
	if err := publishProtectedMarker(journal, projectDataReclaimPurging, digest); err != nil {
		t.Fatal(err)
	}
	if err := parent.Remove(filepath.Join(detached, "data")); err != nil {
		t.Fatal(err)
	}
	if err := parent.Mkdir(s.active, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.apply(t.Context(), projectDataReclaimRequest{resume: true}); !errors.Is(err, ErrProjectReleaseIneligible) {
		t.Fatalf("reclaim ignored a recreated source: %v", err)
	}
	if err := parent.Remove(s.active); err != nil {
		t.Fatal(err)
	}
	if err := s.apply(t.Context(), projectDataReclaimRequest{resume: true}); err != nil {
		t.Fatalf("reclaim did not resume after partial removal: %v", err)
	}
	if _, err := parent.Lstat(s.quarantine); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("quarantine not released: %v", err)
	}
	if _, err := parent.Stat("neighbour"); err != nil {
		t.Fatalf("unrelated directory changed: %v", err)
	}
	if complete, err := protectedMarker(journal, projectDataReclaimComplete, digest); !complete || err != nil {
		t.Fatalf("completion record missing: %t %v", complete, err)
	}
}
