package delivery

import (
	"context"
	"io"
	"os"
	"path/filepath"
)

func (reader *WorkspaceReader) PublishCopy(ctx context.Context, source, target, digest string, authorize func(context.Context) error) (bool, error) {
	if source == target || !ValidWorkspacePath(source) || !ValidWorkspacePath(target) ||
		!hexDigestPattern.MatchString(digest) || authorize == nil {
		return false, errSiteFiles
	}
	parent, err := openFileDestination(reader.root, source)
	if err != nil {
		return false, err
	}
	defer func() { _ = parent.Close() }()
	if err := reader.mount.checkDirectory(parent); err != nil {
		return false, err
	}
	name := filepath.Base(source)
	file, info, err := openWorkspaceRegularFile(parent, name)
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	if info.Size() > WorkspaceDownloadLimit || reader.mount.check(file) != nil {
		return false, errSiteFiles
	}
	revision := workspaceRangeRevision(info)
	if revision == "" {
		return false, errSiteFiles
	}
	gate := func(call context.Context) error {
		current, err := parent.Lstat(name)
		if err != nil || !os.SameFile(info, current) || workspaceRangeRevision(current) != revision {
			return errWorkspaceCopyConflict
		}
		return authorize(call)
	}
	return reader.PublishUpload(ctx, target, digest, info.Size(), func(_ context.Context, offset int64) ([]byte, error) {
		data := make([]byte, min(WorkspaceRangeBytes, info.Size()-offset))
		if _, err := io.ReadFull(io.NewSectionReader(file, offset, int64(len(data))), data); err != nil {
			return nil, err
		}
		return data, nil
	}, gate)
}
