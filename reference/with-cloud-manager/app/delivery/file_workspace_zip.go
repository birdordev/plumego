package delivery

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	WorkspaceArchiveSelection = 20
	workspaceArchiveExpanded  = 64 << 20
	workspaceArchiveEntries   = 512
	workspaceArchiveJournal   = ".plumego-workspace-archives"
)

type WorkspaceArchiveFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type WorkspaceArchive struct {
	ID, Action, Target string
	Files              []WorkspaceArchiveFile
}

type workspaceArchiveRecord struct {
	Action, Target, Sources, Identity, Result string
}

func ValidWorkspaceArchive(action, target string, files []WorkspaceArchiveFile) bool {
	if !ValidWorkspacePath(target) || len(files) == 0 || len(files) > WorkspaceArchiveSelection {
		return false
	}
	seen := make(map[string]bool, len(files))
	for _, file := range files {
		if !ValidWorkspacePath(file.Path) || file.Path == target || seen[file.Path] || !hexDigestPattern.MatchString(file.SHA256) {
			return false
		}
		seen[file.Path] = true
	}
	switch action {
	case "archive":
		return strings.EqualFold(path.Ext(target), ".zip")
	case "extract":
		return len(files) == 1 && strings.EqualFold(path.Ext(files[0].Path), ".zip")
	default:
		return false
	}
}

func (r *WorkspaceReader) PublishArchive(ctx context.Context, plan WorkspaceArchive, authorize func(context.Context) error) (bool, error) {
	if !identifier(plan.ID) || !ValidWorkspaceArchive(plan.Action, plan.Target, plan.Files) || authorize == nil {
		return false, errSiteFiles
	}
	lock, err := r.root.Open(".")
	if err != nil {
		return false, err
	}
	defer func() { _ = lock.Close() }()
	if err := waitForDeliveryLock(ctx, lock); err != nil {
		return false, err
	}
	parent, err := r.openMoveParent(plan.Target)
	if err != nil {
		return false, err
	}
	defer func() { _ = parent.Close() }()
	name := filepath.Base(plan.Target)
	if _, err := parent.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return false, errWorkspaceCopyConflict
	}
	stageName := ".workspace-archive-" + rand.Text()
	if err := parent.Mkdir(stageName, 0700); err != nil {
		return false, err
	}
	defer func() { _ = parent.RemoveAll(stageName) }()
	stage, err := parent.OpenRoot(stageName)
	if err != nil {
		return false, err
	}
	defer func() { _ = stage.Close() }()
	if plan.Action == "archive" {
		return r.publishWorkspaceZip(ctx, plan, stageName, stage, parent, name, authorize)
	}
	return r.publishWorkspaceUnzip(ctx, plan, stage, parent, name, authorize)
}

func (r *WorkspaceReader) publishWorkspaceZip(ctx context.Context, plan WorkspaceArchive, stageName string, stage, parent *os.Root,
	name string, authorize func(context.Context) error,
) (bool, error) {
	const payload = "archive.zip"
	result, err := r.writeWorkspaceZip(ctx, stage, payload, plan.Files)
	if err != nil {
		return false, err
	}
	info, err := stage.Stat(payload)
	if err != nil {
		return false, err
	}
	if err := r.authorizeArchive(ctx, plan, result, info, authorize); err != nil {
		return false, err
	}
	if err := parent.Link(filepath.Join(stageName, payload), name); err != nil {
		return false, err
	}
	observed, err := r.ObserveArchive(ctx, plan)
	if !observed && err == nil {
		err = errWorkspaceCopyConflict
	}
	return true, err
}

func (r *WorkspaceReader) authorizeArchive(ctx context.Context, plan WorkspaceArchive, result string, info os.FileInfo,
	authorize func(context.Context) error,
) error {
	identity, _ := workspaceRangeStat(info)
	if identity == "" {
		return errSiteFiles
	}
	if err := authorize(ctx); err != nil {
		return err
	}
	sources, err := json.Marshal(plan.Files)
	if err != nil {
		return err
	}
	doc, err := json.Marshal(workspaceArchiveRecord{
		Action: plan.Action, Target: plan.Target, Sources: sum(sources), Identity: sum([]byte(identity)), Result: result,
	})
	if err != nil {
		return err
	}
	if err := r.root.Mkdir(workspaceArchiveJournal, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	journal, err := r.openMoveParent(workspaceArchiveJournal + "/receipt.json")
	if err != nil {
		return err
	}
	defer func() { _ = journal.Close() }()
	if err := publishSiteContent(journal, plan.ID+".json", doc); err != nil {
		return err
	}
	if err := syncWorkspaceFolder(r.root); err != nil {
		return err
	}
	return ctx.Err()
}

func (r *WorkspaceReader) ObserveArchive(ctx context.Context, plan WorkspaceArchive) (bool, error) {
	if !identifier(plan.ID) || !ValidWorkspaceArchive(plan.Action, plan.Target, plan.Files) {
		return false, errSiteFiles
	}
	journal, err := r.openMoveParent(workspaceArchiveJournal + "/receipt.json")
	if err != nil {
		return false, err
	}
	defer func() { _ = journal.Close() }()
	raw, err := readSiteDestination(journal, plan.ID+".json")
	var record workspaceArchiveRecord
	sources, encodeErr := json.Marshal(plan.Files)
	if err != nil || encodeErr != nil || decodeSiteJSON(raw, &record) != nil ||
		record.Action != plan.Action || record.Target != plan.Target || record.Sources != sum(sources) {
		return false, errWorkspaceCopyConflict
	}
	parent, err := r.openMoveParent(plan.Target)
	if err != nil {
		return false, err
	}
	defer func() { _ = parent.Close() }()
	name := filepath.Base(plan.Target)
	before, err := parent.Lstat(name)
	if err != nil {
		return false, err
	}
	identity, _ := workspaceRangeStat(before)
	if identity == "" || record.Identity != sum([]byte(identity)) {
		return false, errWorkspaceCopyConflict
	}
	if plan.Action == "archive" {
		file, info, err := openWorkspaceRegularFile(parent, name)
		if err != nil {
			return false, err
		}
		defer func() { _ = file.Close() }()
		if !os.SameFile(before, info) || r.mount.check(file) != nil || info.Size() > WorkspaceDownloadLimit ||
			streamWorkspaceCopy(ctx, io.Discard, file, info, record.Result) != nil {
			return false, errWorkspaceCopyConflict
		}
	} else {
		folder, err := parent.OpenRoot(name)
		if err != nil {
			return false, err
		}
		defer func() { _ = folder.Close() }()
		info, err := folder.Stat(".")
		if err != nil || !before.IsDir() || !os.SameFile(before, info) || r.mount.checkDirectory(folder) != nil {
			return false, errWorkspaceCopyConflict
		}
		digest, err := r.workspaceTreeDigest(ctx, folder)
		if err != nil || digest != record.Result {
			return false, errWorkspaceCopyConflict
		}
	}
	latest, err := parent.Lstat(name)
	if err != nil || !os.SameFile(before, latest) || workspaceRangeRevision(latest) != workspaceRangeRevision(before) {
		return false, errWorkspaceCopyConflict
	}
	return true, syncWorkspaceFolder(parent)
}

type workspaceArchiveWriter struct {
	out       io.Writer
	remaining int64
}

func (w *workspaceArchiveWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, errSiteFiles
	}
	n, err := w.out.Write(p)
	w.remaining -= int64(n)
	return n, err
}

func (r *WorkspaceReader) writeWorkspaceZip(ctx context.Context, stage *os.Root, name string,
	files []WorkspaceArchiveFile,
) (string, error) {
	out, err := stage.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	writer := zip.NewWriter(&workspaceArchiveWriter{out: io.MultiWriter(out, hash), remaining: WorkspaceDownloadLimit})
	remaining := int64(workspaceArchiveExpanded)
	for _, item := range files {
		size, err := r.zipWorkspaceSource(ctx, writer, item, remaining)
		if err != nil {
			return "", errors.Join(err, out.Close())
		}
		remaining -= size
	}
	if err := errors.Join(writer.Close(), out.Sync(), out.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (r *WorkspaceReader) zipWorkspaceSource(ctx context.Context, writer *zip.Writer, item WorkspaceArchiveFile, remaining int64) (int64, error) {
	parent, err := r.openMoveParent(item.Path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = parent.Close() }()
	name := path.Base(item.Path)
	src, info, err := openWorkspaceRegularFile(parent, name)
	if err != nil {
		return 0, err
	}
	defer func() { _ = src.Close() }()
	if r.mount.check(src) != nil || info.Size() > min(WorkspaceDownloadLimit, remaining) {
		return 0, errSiteFiles
	}
	entry, err := writer.Create(item.Path)
	if err != nil {
		return 0, err
	}
	if err := streamWorkspaceCopy(ctx, entry, src, info, item.SHA256); err != nil {
		return 0, err
	}
	latest, err := parent.Lstat(name)
	if err != nil || !os.SameFile(info, latest) || workspaceRangeRevision(info) != workspaceRangeRevision(latest) {
		return 0, errWorkspaceCopyConflict
	}
	return info.Size(), nil
}
