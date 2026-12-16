package delivery

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
)

// SnapshotReclaimIssue 记录本轮不能安全回收的目录和原因，不输出额外文件名。
type SnapshotReclaimIssue struct {
	Directory string `json:"directory"`
	Reason    string `json:"reason"`
}

type reclaimFiles struct {
	manifest string
	payload  string
}

func (r *snapshotRepository) reclaimLayout(dir string, legacy bool) (reclaimFiles, error) {
	if err := privateDirectory(filepath.Join(r.path, dir)); err != nil {
		return reclaimFiles{}, err
	}
	manifest, payload := "manifest.json", "payload"
	if legacy {
		manifest, payload = "bundle.json", "database.sql"
	}
	entries, err := fs.ReadDir(r.root.FS(), dir)
	if err != nil {
		return reclaimFiles{}, err
	}
	var files reclaimFiles
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return files, err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return files, errors.New("unexpected snapshot file type or permissions")
		}
		switch entry.Name() {
		case manifest:
			files.manifest = manifest
		case payload:
			files.payload = payload
		default:
			return files, errors.New("unexpected snapshot directory entry")
		}
	}
	if files.manifest == "" {
		return files, errors.New("snapshot manifest missing")
	}
	return files, nil
}

func (r *snapshotRepository) inspectRetired(ctx context.Context, name string) (snapshotRetentionCandidate, string) {
	item, ok := r.readRetentionCandidate(name)
	if !ok || snapshotRetiredPrefix+item.entry.ManifestSHA256 != name {
		return item, "manifest_unverified"
	}
	files, err := r.reclaimLayout(name, item.legacy)
	if err != nil {
		return item, "unexpected_layout"
	}
	// 载荷可能在上次中断前已经删除，此时仍须保留清单校验。
	if files.payload != "" {
		file, err := r.root.Open(filepath.Join(name, files.payload))
		if err != nil {
			return item, "payload_unreadable"
		}
		if err := errors.Join(verifySnapshot(ctx, file, item.manifest), file.Close()); err != nil {
			return item, "payload_unverified"
		}
	}
	return item, ""
}

func (r *snapshotRepository) reclaimSnapshot(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	item, ok := r.readRetentionCandidate(name)
	if !ok || snapshotRetiredPrefix+item.entry.ManifestSHA256 != name {
		return errors.New("retired snapshot manifest cannot be verified")
	}
	files, err := r.reclaimLayout(name, item.legacy)
	if err != nil {
		return err
	}
	// 只删除计划核对过的文件，目录中途出现其他文件时保留现场。
	if files.payload != "" {
		if err := r.root.Remove(filepath.Join(name, files.payload)); err != nil {
			return err
		}
	}
	if err := syncDeliveryDirectory(filepath.Join(r.path, name)); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.root.Remove(filepath.Join(name, files.manifest)); err != nil {
		return err
	}
	if err := r.root.Remove(name); err != nil {
		return err
	}
	return syncDeliveryDirectory(r.path)
}
