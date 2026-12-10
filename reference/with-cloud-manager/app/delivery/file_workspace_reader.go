package delivery

import (
	"context"
	"errors"
	"os"
)

const remoteWorkspaceTextLimit = 128 << 10

type WorkspaceReader struct {
	root  *os.Root
	mount workspaceBoundary
}

func OpenWorkspaceReader(profile string) (*WorkspaceReader, error) {
	root, err := openWorkspace(profile)
	if err != nil {
		return nil, err
	}
	directory, err := root.Open(".")
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	mount, err := detectWorkspaceMount(directory)
	if err := errors.Join(err, directory.Close()); err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return &WorkspaceReader{root: root, mount: mount}, nil
}

func (reader *WorkspaceReader) Close() error { return reader.root.Close() }

func (reader *WorkspaceReader) Identity() (os.FileInfo, error) {
	info, err := reader.root.Stat(".")
	if err != nil {
		return nil, err
	}
	current, err := os.Lstat(reader.root.Name())
	if err != nil || !current.IsDir() || current.Mode().Perm()&0077 != 0 || !os.SameFile(info, current) {
		return nil, errSiteFiles
	}
	return info, nil
}

func (reader *WorkspaceReader) List(ctx context.Context, dir, after string) (WorkspacePage, error) {
	return reader.ListWithOptions(ctx, dir, WorkspaceListOptions{After: after})
}

func (reader *WorkspaceReader) ListWithOptions(ctx context.Context, dir string, options WorkspaceListOptions) (WorkspacePage, error) {
	return listWorkspace(ctx, reader.root, dir, options, reader.mount)
}

func (reader *WorkspaceReader) ReadText(path string) (WorkspaceText, error) {
	return readWorkspace(reader.root, path, remoteWorkspaceTextLimit, reader.mount)
}
