package delivery

import (
	"context"
	"os"
)

const remoteWorkspaceTextLimit = 128 << 10

type WorkspaceReader struct {
	root *os.Root
}

func OpenWorkspaceReader(profile string) (*WorkspaceReader, error) {
	root, err := openWorkspace(profile)
	if err != nil {
		return nil, err
	}
	return &WorkspaceReader{root: root}, nil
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
	return listWorkspace(ctx, reader.root, dir, options)
}

func (reader *WorkspaceReader) ReadText(path string) (WorkspaceText, error) {
	return readWorkspace(reader.root, path, remoteWorkspaceTextLimit)
}
