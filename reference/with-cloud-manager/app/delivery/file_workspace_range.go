package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	WorkspaceRangeBytes          = 128 << 10
	WorkspaceDownloadLimit       = 16 << 20
	WorkspaceUploadLimit         = 256 << 20
	WorkspaceStreamDownloadLimit = 256 << 20
	WorkspaceTransferLimit       = WorkspaceStreamDownloadLimit
)

type WorkspaceRange struct {
	Body     []byte `json:"body"`
	Revision string `json:"revision"`
	Size     int64  `json:"size"`
	Offset   int64  `json:"offset"`
}

func (reader *WorkspaceReader) ReadRange(ctx context.Context, path string, offset int64, revision string) (_ WorkspaceRange, resultErr error) {
	if !ValidWorkspacePath(path) || offset < 0 || offset >= WorkspaceStreamDownloadLimit ||
		offset%WorkspaceRangeBytes != 0 || (offset != 0 && revision == "") {
		return WorkspaceRange{}, errSiteFiles
	}
	dir, err := openFileDestination(reader.root, path)
	if err != nil {
		return WorkspaceRange{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	if err := reader.mount.checkDirectory(dir); err != nil {
		return WorkspaceRange{}, err
	}
	name := filepath.Base(path)
	file, info, err := openWorkspaceRegularFile(dir, name)
	if err != nil {
		return WorkspaceRange{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	if err := reader.mount.check(file); err != nil {
		return WorkspaceRange{}, err
	}
	version := workspaceRangeRevision(info)
	size := info.Size()
	if version == "" || size > WorkspaceStreamDownloadLimit || offset > size || (offset != 0 && offset == size) ||
		(revision != "" && version != revision) {
		return WorkspaceRange{}, errSiteFiles
	}
	if err := ctx.Err(); err != nil {
		return WorkspaceRange{}, err
	}
	body := make([]byte, min(WorkspaceRangeBytes, size-offset))
	if _, err := file.ReadAt(body, offset); err != nil {
		return WorkspaceRange{}, err
	}
	current, err := dir.Lstat(name)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) || workspaceRangeRevision(current) != version {
		return WorkspaceRange{}, errSiteFiles
	}
	if err := ctx.Err(); err != nil {
		return WorkspaceRange{}, err
	}
	return WorkspaceRange{Body: body, Revision: version, Size: size, Offset: offset}, nil
}

func workspaceRangeRevision(info os.FileInfo) string {
	id, changedAt := workspaceRangeStat(info)
	if id == "" {
		return ""
	}
	return sum(fmt.Appendf(nil, "%s:%s:%d:%d", id, changedAt, info.Size(), info.ModTime().UnixNano()))
}
