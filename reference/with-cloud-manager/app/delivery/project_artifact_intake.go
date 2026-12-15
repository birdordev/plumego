package delivery

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// ProjectArtifactIntake 限定原生项目可从哪个工作区目录接收制品。
type ProjectArtifactIntake struct {
	Workspace string `json:"workspace"`
	Directory string `json:"directory"`
}

func (p ProjectArtifactIntake) Valid() bool {
	return identifier(p.Workspace) && ValidWorkspacePath(p.Directory)
}

type ProjectArtifactUpload struct {
	ID         string `json:"id"`
	Workspace  string `json:"workspace"`
	Generation string `json:"generation"`
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
}

func (p ProjectArtifactUpload) Valid() bool {
	return identifier(p.ID) && identifier(p.Workspace) && ValidWorkspacePath(p.Path) &&
		hexDigestPattern.MatchString(p.SHA256) && hexDigestPattern.MatchString(p.Generation) &&
		p.Size > 0 && p.Size <= WorkspaceUploadLimit
}

func (p ProjectArtifactIntake) Allows(upload ProjectArtifactUpload) bool {
	return p.Valid() && upload.Valid() && p.Workspace == upload.Workspace &&
		filepath.ToSlash(filepath.Dir(upload.Path)) == p.Directory
}

func configureProjectArtifact(project *NativeProject, store string, upload ProjectArtifactUpload, reader *WorkspaceReader) error {
	if reader == nil || !validUnitPath(store) || !disjointSnapshotLocations(reader.root.Name(), store) ||
		!disjointSnapshotLocations(project.Data, store) {
		return ErrProjectReleaseIneligible
	}
	rel, err := filepath.Rel(project.Work, store)
	if err != nil || !ValidWorkspacePath(filepath.ToSlash(rel)) {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	if err := verifyNativeReclaimOwnedPath(store); err != nil {
		return err
	}
	suffix := filepath.Ext(upload.Path)
	switch project.Kind {
	case "generic", "go":
		suffix = ""
	case "java", "nodejs", "php", "python", "dotnet":
		if !slices.Contains([]string{".jar", ".js", ".mjs", ".cjs", ".php", ".py", ".dll"}, suffix) {
			return ErrProjectReleaseIneligible
		}
	}
	project.Artifact, project.ArtifactSHA = filepath.Join(store, upload.SHA256+suffix), upload.SHA256
	return nil
}

func inspectIntakeUnit(ctx context.Context, project NativeProject, upload ProjectArtifactUpload, reader *WorkspaceReader) (ProjectUnit, error) {
	return composeProjectUnit(project, func(path, checksum string, executable bool) error {
		if path == project.Artifact {
			return reader.VerifyUpload(ctx, upload.Path, upload.SHA256, upload.Size)
		}
		return checkProjectArtifact(ctx, path, checksum, executable)
	})
}

func installIntakeArtifact(ctx context.Context, project NativeProject, upload ProjectArtifactUpload, reader *WorkspaceReader) (retErr error) {
	store := filepath.Dir(project.Artifact)
	if _, err := reader.Identity(); err != nil {
		return err
	}
	if err := verifyNativeReclaimOwnedPath(store); err != nil {
		return err
	}
	root, err := os.OpenRoot(store)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	dst := filepath.Base(project.Artifact)
	executable := project.Kind == "generic" || project.Kind == "go"
	mode := os.FileMode(0444)
	if executable {
		mode = 0555
	}
	checkInstalled := func() error {
		info, err := root.Lstat(dst)
		if err != nil || info.Mode().Perm() != mode || !lnmpRootOwned(info) || info.Size() != upload.Size {
			return errors.Join(ErrProjectReleaseIneligible, err)
		}
		return checkProjectArtifact(ctx, project.Artifact, upload.SHA256, executable)
	}
	if _, err := root.Lstat(dst); err == nil {
		return checkInstalled()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	stage := ".project-intake-" + rand.Text()
	out, err := root.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Remove(stage), syncWorkspaceFolder(root)) }()
	if err := stageIntakeArtifact(ctx, reader, upload, out, mode); err != nil {
		return err
	}
	if _, err := reader.Identity(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := root.Link(stage, dst); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return checkInstalled()
}

func stageIntakeArtifact(ctx context.Context, reader *WorkspaceReader, upload ProjectArtifactUpload, out *os.File, mode os.FileMode) (retErr error) {
	defer func() { retErr = errors.Join(retErr, out.Close()) }()
	dir, err := openFileDestination(reader.root, upload.Path)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	if err := reader.mount.checkDirectory(dir); err != nil {
		return err
	}
	name := filepath.Base(upload.Path)
	file, info, err := openWorkspaceRegularFile(dir, name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if info.Size() != upload.Size {
		return ErrProjectReleaseIneligible
	}
	if err := reader.mount.check(file); err != nil {
		return err
	}
	hash := sha256.New()
	in := workspaceCopyReader{ctx: ctx, source: file}
	count, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(in, upload.Size+1))
	if err != nil || count != upload.Size || hex.EncodeToString(hash.Sum(nil)) != upload.SHA256 {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	final, err := dir.Lstat(name)
	revision := workspaceRangeRevision(info)
	if err != nil || !os.SameFile(info, final) || revision == "" || workspaceRangeRevision(final) != revision {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	if err := out.Chmod(mode); err != nil {
		return err
	}
	return out.Sync()
}
