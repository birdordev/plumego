package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

func EditWorkspaceText(profile, path, expected, source string) (WorkspaceText, error) {
	if !ValidWorkspacePath(path) || !hexDigestPattern.MatchString(expected) {
		return WorkspaceText{}, errSiteFiles
	}
	body, err := readPrivate(source, maxWorkspaceText)
	if err != nil || !validWorkspaceText(body) {
		return WorkspaceText{}, errors.New("workspace editor accepts bounded UTF-8 text")
	}
	root, err := openWorkspace(profile)
	if err != nil {
		return WorkspaceText{}, err
	}
	defer func() { _ = root.Close() }()
	result, _, err := editWorkspaceText(context.Background(), root, path, expected, body, "", nil)
	return result, err
}

func (reader *WorkspaceReader) EditText(ctx context.Context, path, expected string, body []byte, authorize func(context.Context) error) (WorkspaceText, bool, error) {
	if authorize == nil || len(body) > remoteWorkspaceTextLimit {
		return WorkspaceText{}, false, errSiteFiles
	}
	return editWorkspaceText(ctx, reader.root, path, expected, body, reader.mount, authorize)
}

func editWorkspaceText(ctx context.Context, root *os.Root, path, expected string, body []byte, mount workspaceBoundary, authorize func(context.Context) error) (WorkspaceText, bool, error) {
	if !ValidWorkspacePath(path) || !hexDigestPattern.MatchString(expected) || !validWorkspaceText(body) {
		return WorkspaceText{}, false, errSiteFiles
	}
	dir, err := openFileDestination(root, path)
	if err != nil {
		return WorkspaceText{}, false, err
	}
	defer func() { _ = dir.Close() }()
	if err := mount.checkDirectory(dir); err != nil {
		return WorkspaceText{}, false, err
	}
	name := filepath.Base(path)
	lock := ".edit-" + sum([]byte(name))
	if err := dir.Mkdir(lock, 0700); err != nil {
		return WorkspaceText{}, false, errors.New("another edit is in progress")
	}
	defer func() { _ = dir.Remove(lock) }()
	original, err := dir.Lstat(name)
	if err != nil || !original.Mode().IsRegular() {
		return WorkspaceText{}, false, errSiteFiles
	}
	previous, err := readLimitedWorkspaceText(dir, name, maxWorkspaceText, mount)
	if errors.Is(err, errWorkspaceMountBoundary) {
		return WorkspaceText{}, false, err
	}
	if err != nil || sum(previous) != expected {
		return WorkspaceText{}, false, errors.New("workspace file revision changed")
	}
	if sum(body) == expected {
		return WorkspaceText{Path: path, SHA256: expected}, false, nil
	}
	temp := lock + "/new"
	if err := publishSiteContent(dir, temp, body); err != nil {
		return WorkspaceText{}, false, err
	}
	defer func() { _ = dir.Remove(temp) }()
	if err := dir.Chmod(temp, original.Mode().Perm()); err != nil {
		return WorkspaceText{}, false, err
	}
	if !workspaceTextMatches(dir, name, original, expected, mount) {
		return WorkspaceText{}, false, errors.New("workspace file revision changed")
	}
	if err := ctx.Err(); err != nil {
		return WorkspaceText{}, false, err
	}
	if authorize != nil {
		if err := authorize(ctx); err != nil {
			return WorkspaceText{}, false, err
		}
	}
	versionName := ".version-" + sum([]byte(name+"\x00"+expected))
	if err := publishSiteContent(dir, versionName, previous); err != nil {
		saved, readErr := readLimitedWorkspaceText(dir, versionName, maxWorkspaceText, mount)
		if readErr != nil || sum(saved) != expected {
			return WorkspaceText{}, false, err
		}
	}
	if !workspaceTextMatches(dir, name, original, expected, mount) {
		return WorkspaceText{}, false, errors.New("workspace file revision changed")
	}
	if err := ctx.Err(); err != nil {
		return WorkspaceText{}, false, err
	}
	if err := dir.Rename(temp, name); err != nil {
		return WorkspaceText{}, false, err
	}
	folder, err := dir.Open(".")
	if err != nil {
		return WorkspaceText{}, true, err
	}
	if err := errors.Join(folder.Sync(), folder.Close()); err != nil {
		return WorkspaceText{}, true, err
	}
	return WorkspaceText{Path: path, SHA256: sum(body)}, true, nil
}

func workspaceTextMatches(dir *os.Root, name string, original os.FileInfo, expected string, mount workspaceBoundary) bool {
	current, err := dir.Lstat(name)
	if err != nil || !os.SameFile(original, current) || current.Mode() != original.Mode() {
		return false
	}
	latest, err := readLimitedWorkspaceText(dir, name, maxWorkspaceText, mount)
	return err == nil && sum(latest) == expected
}

func WorkspaceMkdir(profile, path string) error {
	if !ValidWorkspacePath(path) {
		return errSiteFiles
	}
	root, err := openWorkspace(profile)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	parent, err := openFileDestination(root, path)
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	if err := parent.Mkdir(filepath.Base(path), 0700); err != nil {
		return err
	}
	directory, err := parent.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
