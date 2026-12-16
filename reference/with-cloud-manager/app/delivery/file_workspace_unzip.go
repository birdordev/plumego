package delivery

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func (r *WorkspaceReader) publishWorkspaceExtraction(ctx context.Context, plan WorkspaceArchive, stage, parent *os.Root,
	name string, authorize func(context.Context) error,
) (_ bool, retErr error) {
	const tree = "tree"
	if err := stage.Mkdir(tree, 0700); err != nil {
		return false, err
	}
	staged, err := stage.OpenRoot(tree)
	if err != nil {
		return false, err
	}
	defer func() { retErr = errors.Join(retErr, staged.Close()) }()
	limits := archiveLimits(plan.Files)
	if err := r.stageWorkspaceExtraction(ctx, stage, staged, plan.Files[0], limits); err != nil {
		return false, err
	}
	digest, err := r.workspaceTreeDigest(ctx, staged, limits)
	if err != nil {
		return false, err
	}
	atomic, err := workspaceExclusiveRenameSupported(stage)
	if err != nil {
		return false, err
	}
	if atomic {
		return r.publishStagedExtraction(ctx, plan, stage, staged, parent, tree, name, digest, authorize)
	}
	return r.copyStagedExtraction(ctx, plan, staged, parent, name, digest, authorize)
}

func (r *WorkspaceReader) copyStagedExtraction(ctx context.Context, plan WorkspaceArchive, staged, parent *os.Root,
	name, digest string, authorize func(context.Context) error,
) (_ bool, retErr error) {
	if err := authorize(ctx); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := parent.Mkdir(name, 0700); err != nil {
		return false, err
	}
	dest, err := parent.OpenRoot(name)
	if err != nil {
		return true, err
	}
	defer func() { retErr = errors.Join(retErr, dest.Close()) }()
	info, err := dest.Stat(".")
	if err != nil || r.mount.checkDirectory(dest) != nil {
		return true, errWorkspaceCopyConflict
	}
	if err := r.authorizeArchive(ctx, plan, digest, info, authorize); err != nil {
		return true, err
	}
	if err := r.walkWorkspaceArchive(ctx, staged, ".", func(rel string, entry fs.DirEntry) error {
		return r.publishWorkspaceArchiveEntry(ctx, staged, dest, rel, entry.IsDir(), archiveLimits(plan.Files).file)
	}); err != nil {
		return true, err
	}
	verified, err := r.workspaceTreeDigest(ctx, dest, archiveLimits(plan.Files))
	latest, currentErr := parent.Lstat(name)
	if err != nil || verified != digest || currentErr != nil || !os.SameFile(info, latest) {
		return true, errWorkspaceCopyConflict
	}
	return true, errors.Join(syncWorkspaceFolder(dest), syncWorkspaceFolder(parent))
}

func (r *WorkspaceReader) publishWorkspaceArchiveEntry(ctx context.Context, staged, dest *os.Root, rel string, directory bool, limit int64) (retErr error) {
	parent, err := openFileDestination(dest, rel)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	if err := r.mount.checkDirectory(parent); err != nil {
		return err
	}
	name := path.Base(rel)
	if directory {
		if err := parent.Mkdir(name, 0700); err != nil {
			return err
		}
	} else {
		src, err := staged.Open(rel)
		if err != nil {
			return err
		}
		out, err := parent.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return errors.Join(err, src.Close())
		}
		size, copyErr := io.Copy(out, io.LimitReader(workspaceCopyReader{ctx: ctx, source: src}, limit+1))
		if size > limit {
			copyErr = errors.Join(copyErr, errSiteFiles)
		}
		if err := errors.Join(copyErr, out.Sync(), out.Close(), src.Close()); err != nil {
			return err
		}
	}
	return syncWorkspaceFolder(parent)
}

func (r *WorkspaceReader) stageWorkspaceExtraction(ctx context.Context, stage, staged *os.Root, item WorkspaceArchiveFile, limits workspaceArchiveLimits) (retErr error) {
	parent, err := r.openMoveParent(item.Path)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	src, info, err := openWorkspaceRegularFile(parent, path.Base(item.Path))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, src.Close()) }()
	if info.Size() > limits.file || item.Size != nil && *item.Size != info.Size() {
		return errSiteFiles
	}
	if err := r.mount.check(src); err != nil {
		return err
	}
	payload, err := stage.OpenFile("input", os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, payload.Close()) }()
	if err := streamWorkspaceCopy(ctx, payload, src, info, item.SHA256); err != nil {
		return err
	}
	if WorkspaceArchiveFormat(item.Path) == "tar.gz" {
		return extractWorkspaceTarGzip(ctx, staged, io.NewSectionReader(payload, 0, info.Size()), limits)
	}
	metadata := &workspaceZipReader{ctx: ctx, file: payload, remaining: 1 << 20, parsing: true}
	archive, err := zip.NewReader(metadata, info.Size())
	if err != nil || len(archive.File) == 0 || len(archive.File) > workspaceArchiveEntries {
		return errors.Join(errSiteFiles, err)
	}
	metadata.parsing = false
	return extractWorkspaceZip(ctx, staged, archive, limits)
}

type workspaceZipReader struct {
	ctx       context.Context
	file      io.ReaderAt
	remaining int64
	parsing   bool
}

func (r *workspaceZipReader) ReadAt(p []byte, offset int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.parsing && int64(len(p)) > r.remaining {
		return 0, errSiteFiles
	}
	n, err := r.file.ReadAt(p, offset)
	if r.parsing {
		r.remaining -= int64(n)
	}
	return n, err
}

func extractWorkspaceZip(ctx context.Context, root *os.Root, archive *zip.Reader, limits workspaceArchiveLimits) error {
	seen := make(map[string]bool, len(archive.File))
	nodes := make(map[string]bool, len(archive.File))
	remaining := uint64(limits.tree)
	for _, entry := range archive.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := entry.Mode().IsDir()
		name := entry.Name
		if dir {
			name = strings.TrimSuffix(name, "/")
		}
		if !ValidWorkspacePath(name) || name == "." || seen[name] ||
			(!dir && !entry.Mode().IsRegular()) || entry.UncompressedSize64 > min(remaining, uint64(limits.file)) {
			return errSiteFiles
		}
		seen[name] = true
		if err := reserveWorkspaceArchivePath(nodes, name, dir); err != nil {
			return err
		}
		local := filepath.FromSlash(name)
		if dir {
			if entry.UncompressedSize64 != 0 {
				return errSiteFiles
			}
			if err := root.MkdirAll(local, 0700); err != nil {
				return err
			}
			continue
		}
		if err := root.MkdirAll(filepath.Dir(local), 0700); err != nil {
			return err
		}
		if err := copyWorkspaceZipEntry(ctx, root, entry, local); err != nil {
			return err
		}
		remaining -= entry.UncompressedSize64
	}
	return nil
}

func copyWorkspaceZipEntry(ctx context.Context, root *os.Root, entry *zip.File, name string) error {
	src, err := entry.Open()
	if err != nil {
		return err
	}
	out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.Join(err, src.Close())
	}
	n, err := io.Copy(out, io.LimitReader(workspaceCopyReader{ctx: ctx, source: src}, int64(entry.UncompressedSize64)+1))
	if n != int64(entry.UncompressedSize64) {
		err = errors.Join(err, errSiteFiles)
	}
	return errors.Join(err, src.Close(), out.Sync(), out.Close())
}

func (r *WorkspaceReader) workspaceTreeDigest(ctx context.Context, root *os.Root, limits workspaceArchiveLimits) (string, error) {
	hash := sha256.New()
	remaining := limits.tree
	err := r.walkWorkspaceArchive(ctx, root, ".", func(rel string, entry fs.DirEntry) (retErr error) {
		parent, err := openFileDestination(root, rel)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, parent.Close()) }()
		if r.mount.checkDirectory(parent) != nil {
			return errSiteFiles
		}
		if entry.IsDir() {
			_, err := fmt.Fprintf(hash, "dir\x00%s\x00", rel)
			return err
		}
		file, info, err := openWorkspaceRegularFile(parent, path.Base(rel))
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, file.Close()) }()
		if info.Size() > min(limits.file, remaining) || r.mount.check(file) != nil {
			return errSiteFiles
		}
		if _, err := fmt.Fprintf(hash, "file\x00%s\x00%d\x00", rel, info.Size()); err != nil {
			return err
		}
		n, err := io.Copy(hash,
			io.LimitReader(workspaceCopyReader{ctx: ctx, source: file}, info.Size()+1))
		if err != nil || n != info.Size() {
			return errWorkspaceCopyConflict
		}
		latest, err := parent.Lstat(path.Base(rel))
		if err != nil || !os.SameFile(info, latest) || workspaceRangeRevision(info) != workspaceRangeRevision(latest) {
			return errWorkspaceCopyConflict
		}
		remaining -= n
		return nil
	})
	return hex.EncodeToString(hash.Sum(nil)), err
}

func (r *WorkspaceReader) walkWorkspaceArchive(ctx context.Context, root *os.Root, directory string, visit func(string, fs.DirEntry) error) error {
	remaining := workspaceArchiveEntries
	return r.walkWorkspaceArchiveLimit(ctx, root, directory, &remaining, visit)
}

func (r *WorkspaceReader) walkWorkspaceArchiveLimit(ctx context.Context, root *os.Root, directory string, remaining *int,
	visit func(string, fs.DirEntry) error,
) (retErr error) {
	target, err := openFileDestination(root, path.Join(directory, "entry"))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, target.Close()) }()
	file, err := target.Open(".")
	if err != nil {
		return err
	}
	if err := r.mount.check(file); err != nil {
		return errors.Join(err, file.Close())
	}
	entries, err := file.ReadDir(*remaining + 1)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if len(entries) > *remaining {
		return errSiteFiles
	}
	*remaining -= len(entries)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel := path.Join(directory, entry.Name())
		if !ValidWorkspacePath(rel) {
			return errSiteFiles
		}
		if err := visit(rel, entry); err != nil {
			return err
		}
		if entry.IsDir() {
			if err := r.walkWorkspaceArchiveLimit(ctx, root, rel, remaining, visit); err != nil {
				return err
			}
		}
	}
	return nil
}
