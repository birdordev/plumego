package localruntime

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyUploadedProjectRelease(t *testing.T, ctx context.Context, cfg collectorConfig, source, endpoint, dataRoot string, uid, gid int) OperationPlan {
	t.Helper()
	name := "incoming-" + source
	data := filepath.Join(dataRoot, name)
	if err := os.Mkdir(data, 0700); err != nil {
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
	store := filepath.Join(filepath.Dir(cfg.ProjectReleases[0]), "v1", "received")
	if err := os.Mkdir(store, 0755); err != nil {
		t.Fatal(err)
	}
	uploadRoot := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(filepath.Join(uploadRoot, "incoming"), 0700); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(t.TempDir(), "workspace.json")
	writeProjectWebJSON(t, workspace, delivery.FileWorkspace{Root: uploadRoot})
	cfg.Workspaces = []workspaceMount{{Name: "artifacts", Profile: workspace, AllowUpload: true}}
	workspaceID, err := os.Stat(uploadRoot)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(filepath.Join(filepath.Dir(cfg.ProjectReleases[1]), "v2", "server"))
	if err != nil {
		t.Fatal(err)
	}
	upload := delivery.ProjectArtifactUpload{ID: "00000000-0000-4000-8000-000000000086",
		Workspace: "artifacts", Generation: trafficFileID(workspaceID), Path: "incoming/server",
		SHA256: digest(binary), Size: int64(len(binary))}
	reader, err := delivery.OpenWorkspaceReader(workspace)
	if err != nil {
		t.Fatal(err)
	}
	wrote, uploadErr := reader.PublishUpload(ctx, upload.Path, upload.SHA256, upload.Size,
		func(_ context.Context, offset int64) ([]byte, error) {
			return binary[offset:min(upload.Size, offset+delivery.WorkspaceRangeBytes)], nil
		},
		func(context.Context) error { return nil })
	if err := errors.Join(uploadErr, reader.Close()); !wrote || err != nil {
		t.Fatalf("workspace upload: %t %v", wrote, err)
	}
	template := filepath.Join(t.TempDir(), "artifact-template.json")
	writeProjectWebJSON(t, template, delivery.ProjectRegistrationTemplate{
		ReleaseProfile: cfg.ProjectReleases[0], DataRoot: dataRoot, NamePrefix: "incoming-",
		ArtifactIntake: delivery.ProjectArtifactIntake{Workspace: "artifacts", Directory: "incoming"}, ArtifactStore: store,
	})
	cfg.ProjectRegistrations = []string{template}
	target, err := describeProjectRegistration(template, cfg.ProjectRegistry)
	if err != nil {
		t.Fatal(err)
	}
	draft := delivery.ProjectRegistrationDraft{Name: name, Version: "v1", Upload: upload,
		Limits: delivery.ProjectResourceLimits{MemoryMiB: 48, CPUMilli: 200}}
	p, err := prepareProjectRegistration(ctx, cfg, template, target, draft)
	if err != nil {
		t.Fatal(err)
	}
	published := filepath.Join(store, upload.SHA256)
	if _, err := os.Stat(published); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preflight wrote the immutable artifact: %v", err)
	}
	op := Operation{OperationInput: OperationInput{ID: "register-uploaded", Plan: *p}}
	sourcePath := filepath.Join(uploadRoot, filepath.FromSlash(upload.Path))
	assertProjectWebOperation(t, ctx, cfg, op, true, func(context.Context) error {
		return os.WriteFile(sourcePath, []byte("drift"), 0600)
	}, "", true)
	if _, err := os.Stat(published); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("changed upload installed a release artifact: %v", err)
	}
	if err := os.WriteFile(sourcePath, binary, 0600); err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error { return nil }
	assertProjectWebOperation(t, ctx, cfg, op, true, allow, "registered", false)
	info, err := os.Stat(published)
	if err != nil || info.Mode().Perm() != 0555 {
		t.Fatalf("registered artifact is not read-only and executable: %v %v", info, err)
	}
	if err := os.Remove(sourcePath); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	op.WriteAuthorizedAt = &now
	assertProjectWebOperation(t, ctx, cfg, op, false, nil, "registered", false)
	targets, paths, err := describeProjectReleaseCatalog(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	key := (projectReleaseTarget{Action: "deploy", ProjectReleaseDescriptor: delivery.ProjectReleaseDescriptor{Name: name, Version: draft.Version}}).key()
	deploy, err := prepareProjectReleasePreflight(ctx, paths[key], targets[key], delivery.ProjectResourceLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if deploy.ArtifactSHA256 != p.ArtifactSHA256 {
		t.Fatal("imported registration and deployment artifacts differ")
	}
	assertProjectWebOperation(t, ctx, cfg, Operation{OperationInput: OperationInput{ID: "deploy-uploaded", Plan: *deploy}},
		true, allow, "running", false)
	assertProjectWebBody(t, endpoint, "v2")
	if written, err := os.ReadFile(filepath.Join(data, "version")); err != nil || !bytes.Equal(written, []byte("v2")) {
		t.Fatalf("uploaded executable did not write project data: %q %v", written, err)
	}
	if export := os.Getenv("CMP_TEST_PROJECT_ARTIFACT_FILE"); export != "" {
		if err := os.WriteFile(export, binary, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return *p
}
