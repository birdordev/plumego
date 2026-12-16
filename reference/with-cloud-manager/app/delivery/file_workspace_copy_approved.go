package delivery

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func (reader *WorkspaceReader) PublishCopy(ctx context.Context, source, target, digest string, size int64, authorize func(context.Context) error) (published bool, resultErr error) {
	if source == target || !ValidWorkspacePath(source) || !ValidWorkspacePath(target) ||
		!hexDigestPattern.MatchString(digest) || authorize == nil {
		return false, errSiteFiles
	}
	parent, err := openFileDestination(reader.root, source)
	if err != nil {
		return false, err
	}
	defer func() { resultErr = errors.Join(resultErr, parent.Close()) }()
	if err := reader.mount.checkDirectory(parent); err != nil {
		return false, err
	}
	name := filepath.Base(source)
	file, info, err := openWorkspaceRegularFile(parent, name)
	if err != nil {
		return false, err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	if !validWorkspaceTransferSize(size, info.Size()) {
		return false, errSiteFiles
	}
	if err := reader.mount.check(file); err != nil {
		return false, err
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
	buffer := make([]byte, min(WorkspaceRangeBytes, info.Size()))
	return reader.PublishUpload(ctx, target, digest, info.Size(), func(call context.Context, offset int64) ([]byte, error) {
		if err := call.Err(); err != nil {
			return nil, err
		}
		data := buffer[:min(WorkspaceRangeBytes, info.Size()-offset)]
		if _, err := io.ReadFull(io.NewSectionReader(file, offset, int64(len(data))), data); err != nil {
			return nil, err
		}
		return data, nil
	}, gate)
}

func validWorkspaceTransferSize(approved, actual int64) bool {
	if approved == 0 {
		return actual >= 0 && actual <= WorkspaceDownloadLimit
	}
	return approved > 0 && approved <= WorkspaceTransferLimit && approved == actual
}
