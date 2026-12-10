package delivery

import (
	"errors"
	"os"
)

var errWorkspaceMountBoundary = errors.New("workspace entry crosses the configured mount")

type workspaceBoundary string

func (boundary workspaceBoundary) check(file *os.File) error {
	if boundary == "" {
		return nil
	}
	mount, err := detectWorkspaceMount(file)
	if err != nil {
		return err
	}
	if boundary != mount {
		return errWorkspaceMountBoundary
	}
	return nil
}

func (boundary workspaceBoundary) checkDirectory(root *os.Root) error {
	if boundary == "" {
		return nil
	}
	file, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	return boundary.check(file)
}

func (boundary workspaceBoundary) includes(root *os.Root, name string, expected os.FileInfo) (bool, error) {
	if boundary == "" {
		return true, nil
	}
	file, err := openWorkspaceReadOnly(root, name)
	if errors.Is(err, os.ErrPermission) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if !os.SameFile(info, expected) {
		return false, errSiteFiles
	}
	err = boundary.check(file)
	if errors.Is(err, errWorkspaceMountBoundary) {
		return false, nil
	}
	return err == nil, err
}
