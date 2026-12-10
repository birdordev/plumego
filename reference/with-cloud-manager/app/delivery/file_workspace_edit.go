package delivery

import (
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
	dir, err := openFileDestination(root, path)
	if err != nil {
		return WorkspaceText{}, err
	}
	defer func() { _ = dir.Close() }()
	name := filepath.Base(path)
	lock := ".edit-" + sum([]byte(name))
	if err := dir.Mkdir(lock, 0700); err != nil {
		return WorkspaceText{}, errors.New("another edit is in progress")
	}
	defer func() { _ = dir.Remove(lock) }()
	original, err := dir.Lstat(name)
	if err != nil || !original.Mode().IsRegular() {
		return WorkspaceText{}, errSiteFiles
	}
	previous, err := readWorkspaceText(dir, name)
	if err != nil || sum(previous) != expected {
		return WorkspaceText{}, errors.New("workspace file revision changed")
	}
	if sum(body) == expected {
		return WorkspaceText{Path: path, SHA256: expected}, nil
	}
	versionName := ".version-" + sum([]byte(name+"\x00"+expected))
	if err := publishSiteContent(dir, versionName, previous); err != nil {
		saved, readErr := readWorkspaceText(dir, versionName)
		if readErr != nil || sum(saved) != expected {
			return WorkspaceText{}, err
		}
	}
	temp := lock + "/new"
	if err := publishSiteContent(dir, temp, body); err != nil {
		return WorkspaceText{}, err
	}
	defer func() { _ = dir.Remove(temp) }()
	if err := dir.Chmod(temp, original.Mode().Perm()); err != nil {
		return WorkspaceText{}, err
	}
	current, err := dir.Lstat(name)
	if err != nil || !os.SameFile(original, current) || current.Mode() != original.Mode() {
		return WorkspaceText{}, errors.New("workspace file revision changed")
	}
	latest, err := readWorkspaceText(dir, name)
	if err != nil || sum(latest) != expected {
		return WorkspaceText{}, errors.New("workspace file revision changed")
	}
	if err := dir.Rename(temp, name); err != nil {
		return WorkspaceText{}, err
	}
	folder, err := dir.Open(".")
	if err != nil {
		return WorkspaceText{}, err
	}
	if err := errors.Join(folder.Sync(), folder.Close()); err != nil {
		return WorkspaceText{}, err
	}
	return WorkspaceText{Path: path, SHA256: sum(body)}, nil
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
