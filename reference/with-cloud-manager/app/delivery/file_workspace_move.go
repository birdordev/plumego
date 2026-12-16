package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const workspaceMoveJournal = ".plumego-workspace-moves"

type WorkspaceMove struct {
	ID, Source, Target, SHA256 string
	Size                       int64 `json:",omitempty"`
}

type workspaceMoveRecord struct {
	WorkspaceMove
	FileIdentity string
}

func (m WorkspaceMove) valid() bool {
	return identifier(m.ID) && ValidWorkspacePath(m.Source) && ValidWorkspacePath(m.Target) &&
		m.Source != m.Target && hexDigestPattern.MatchString(m.SHA256) && m.Size >= 0 && m.Size <= WorkspaceTransferLimit
}

func (r *WorkspaceReader) PublishMove(ctx context.Context, m WorkspaceMove, authorize func(context.Context) error) (bool, error) {
	if !m.valid() || authorize == nil {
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
	source, err := r.openMoveParent(m.Source)
	if err != nil {
		return false, err
	}
	defer func() { _ = source.Close() }()
	target, err := r.openMoveParent(m.Target)
	if err != nil {
		return false, err
	}
	defer func() { _ = target.Close() }()
	sourceName, targetName := filepath.Base(m.Source), filepath.Base(m.Target)
	if _, err := target.Lstat(targetName); !errors.Is(err, os.ErrNotExist) {
		return false, errWorkspaceCopyConflict
	}
	file, info, err := openWorkspaceRegularFile(source, sourceName)
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	identity, _ := workspaceRangeStat(info)
	if identity == "" || !validWorkspaceTransferSize(m.Size, info.Size()) {
		return false, errWorkspaceCopyConflict
	}
	if err := r.mount.check(file); err != nil {
		return false, err
	}
	if err := streamWorkspaceCopy(ctx, io.Discard, file, info, m.SHA256); err != nil {
		return false, err
	}
	if err := authorize(ctx); err != nil {
		return false, err
	}
	record := workspaceMoveRecord{WorkspaceMove: m, FileIdentity: sum([]byte(identity))}
	if err := r.recordMove(record); err != nil {
		return false, err
	}
	current, err := source.Lstat(sourceName)
	if err != nil || !os.SameFile(info, current) || workspaceRangeRevision(info) != workspaceRangeRevision(current) {
		return false, errWorkspaceCopyConflict
	}
	if err := r.root.Link(filepath.FromSlash(m.Source), filepath.FromSlash(m.Target)); err != nil {
		return false, err
	}
	if err := syncWorkspaceFolder(target); err != nil {
		return true, err
	}
	if err := authorize(ctx); err != nil {
		return true, err
	}
	old, oldErr := source.Lstat(sourceName)
	linked, linkErr := target.Lstat(targetName)
	if oldErr != nil || linkErr != nil || !os.SameFile(info, old) || !os.SameFile(old, linked) ||
		old.Size() != info.Size() || old.Mode() != info.Mode() || !old.ModTime().Equal(info.ModTime()) {
		return true, errWorkspaceCopyConflict
	}
	if err := source.Remove(sourceName); err != nil {
		return true, err
	}
	return true, syncWorkspaceFolder(source)
}

func (r *WorkspaceReader) ObserveMove(ctx context.Context, m WorkspaceMove) (bool, error) {
	if !m.valid() {
		return false, errSiteFiles
	}
	journal, err := r.openMoveParent(workspaceMoveJournal + "/receipt.json")
	if err != nil {
		return false, err
	}
	defer func() { _ = journal.Close() }()
	raw, err := readSiteDestination(journal, m.ID+".json")
	var record workspaceMoveRecord
	if err != nil || decodeSiteJSON(raw, &record) != nil || record.WorkspaceMove != m {
		return false, errWorkspaceCopyConflict
	}
	source, err := r.openMoveParent(m.Source)
	if err != nil {
		return false, err
	}
	defer func() { _ = source.Close() }()
	if _, err := source.Lstat(filepath.Base(m.Source)); !errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	target, err := r.openMoveParent(m.Target)
	if err != nil {
		return false, err
	}
	defer func() { _ = target.Close() }()
	name := filepath.Base(m.Target)
	file, info, err := openWorkspaceRegularFile(target, name)
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	identity, _ := workspaceRangeStat(info)
	if identity == "" || sum([]byte(identity)) != record.FileIdentity || !validWorkspaceTransferSize(m.Size, info.Size()) {
		return false, errWorkspaceCopyConflict
	}
	if err := r.mount.check(file); err != nil {
		return false, err
	}
	if err := streamWorkspaceCopy(ctx, io.Discard, file, info, m.SHA256); err != nil {
		return false, err
	}
	latest, err := target.Lstat(name)
	if err != nil || !os.SameFile(info, latest) || workspaceRangeRevision(info) != workspaceRangeRevision(latest) {
		return false, errWorkspaceCopyConflict
	}
	return true, errors.Join(syncWorkspaceFolder(source), syncWorkspaceFolder(target))
}

func (r *WorkspaceReader) openMoveParent(path string) (*os.Root, error) {
	parent, err := openFileDestination(r.root, path)
	if err != nil {
		return nil, err
	}
	if err := r.mount.checkDirectory(parent); err != nil {
		return nil, errors.Join(err, parent.Close())
	}
	return parent, nil
}

func (r *WorkspaceReader) recordMove(record workspaceMoveRecord) error {
	if err := r.root.Mkdir(workspaceMoveJournal, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	journal, err := r.openMoveParent(workspaceMoveJournal + "/receipt.json")
	if err != nil {
		return err
	}
	defer func() { _ = journal.Close() }()
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := publishSiteContent(journal, record.ID+".json", body); err != nil {
		return err
	}
	return syncWorkspaceFolder(r.root)
}
