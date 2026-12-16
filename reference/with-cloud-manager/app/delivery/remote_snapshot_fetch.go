package delivery

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
)

const snapshotFetchPrefix = ".snapshot-fetch-"

func fetchStageName(id, checksum string) string {
	return snapshotFetchPrefix + sum([]byte(id+"\x00"+checksum))
}

func loadFetchTransfer(ctx context.Context, profile, checksum string) (SnapshotTransfer, error) {
	if !hexDigestPattern.MatchString(checksum) {
		return SnapshotTransfer{}, errSnapshotTransfer
	}
	return loadTransfer(ctx, profile)
}

func FetchSnapshot(ctx context.Context, profile, checksum string) (SnapshotTransferReceipt, error) {
	t, err := loadFetchTransfer(ctx, profile, checksum)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	return t.fetch(ctx, checksum, nil)
}

func (t SnapshotTransfer) fetch(ctx context.Context, checksum string, validate func(SnapshotManifest) error) (_ SnapshotTransferReceipt, retErr error) {
	repo, err := openSnapshotRepository(ctx, t.Repository)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	if _, err := repo.root.Lstat(t.BackupID); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return SnapshotTransferReceipt{}, err
		}
		return t.verifyPublishedFetch(ctx, checksum, validate)
	}

	manifest, meta, err := t.fetchManifest(ctx, checksum)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	if validate != nil {
		if err := validate(meta); err != nil {
			return SnapshotTransferReceipt{}, err
		}
	}
	name := fetchStageName(t.BackupID, checksum)
	limit, err := repo.reserve(ctx, t.BackupID, name)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	if meta.Bytes > limit {
		return SnapshotTransferReceipt{}, errSnapshotQuota
	}
	if repo.lock == nil {
		// 在不支持仓库锁的平台保留每次下载独立暂存。
		stage, err := os.MkdirTemp(t.Repository, snapshotFetchPrefix)
		if err != nil {
			return SnapshotTransferReceipt{}, err
		}
		name = filepath.Base(stage)
		defer func() { retErr = errors.Join(retErr, repo.root.RemoveAll(name)) }()
	}
	resumed, err := t.populateFetch(ctx, repo, name, checksum, manifest, meta)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	if err := repo.publish(ctx, name, t.BackupID); err != nil {
		return SnapshotTransferReceipt{}, err
	}
	return SnapshotTransferReceipt{ID: meta.ID, ManifestSHA256: checksum, Bytes: meta.Bytes, Backend: t.Backend, ResumedBytes: resumed}, nil
}

func (t SnapshotTransfer) fetchManifest(ctx context.Context, checksum string) ([]byte, SnapshotManifest, error) {
	return t.fetchRemoteManifest(ctx, checksum, "manifest.json")
}

func (t SnapshotTransfer) fetchRemoteManifest(ctx context.Context, checksum, filename string) ([]byte, SnapshotManifest, error) {
	manifest, err := t.smallOutput(ctx, 64<<10, "cat", t.remotePath(checksum, filename))
	var meta SnapshotManifest
	if err != nil || sum(manifest) != checksum || decodeSiteJSON(manifest, &meta) != nil || meta.ID != t.BackupID ||
		meta.Version != 1 || meta.Bytes <= 0 || meta.Bytes > maxSnapshotBytes ||
		!hexDigestPattern.MatchString(meta.SHA256) || meta.CreatedAt.IsZero() {
		return nil, meta, errSnapshotTransfer
	}
	return manifest, meta, nil
}

func (t SnapshotTransfer) verifyPublishedFetch(ctx context.Context, checksum string, validate func(SnapshotManifest) error) (_ SnapshotTransferReceipt, retErr error) {
	body, err := readPrivate(filepath.Join(t.Repository, t.BackupID, "manifest.json"), 64<<10)
	var expected SnapshotManifest
	if err != nil || sum(body) != checksum || decodeSiteJSON(body, &expected) != nil {
		return SnapshotTransferReceipt{}, errSnapshotExists
	}
	meta, file, err := openSnapshot(t.Repository, t.BackupID)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if meta != expected {
		return SnapshotTransferReceipt{}, errSnapshotTransfer
	}
	if validate != nil {
		if err := validate(meta); err != nil {
			return SnapshotTransferReceipt{}, err
		}
	}
	if err := verifySnapshot(ctx, file, meta); err != nil {
		return SnapshotTransferReceipt{}, err
	}
	return SnapshotTransferReceipt{ID: meta.ID, ManifestSHA256: checksum, Bytes: meta.Bytes, Backend: t.Backend}, nil
}

func (t SnapshotTransfer) populateFetch(ctx context.Context, repo *snapshotRepository, name, checksum string, manifest []byte, meta SnapshotManifest) (int64, error) {
	if err := repo.root.Mkdir(name, 0700); err == nil {
		if err := syncDeliveryDirectory(repo.path); err != nil {
			return 0, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return 0, err
	}
	info, err := repo.root.Lstat(name)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return 0, errSnapshotTransfer
	}
	stage, err := repo.root.OpenRoot(name)
	if err != nil {
		return 0, err
	}
	offset, populateErr := t.fillFetchPayload(ctx, stage, checksum, meta)
	if populateErr == nil {
		populateErr = publishSiteContent(stage, "manifest.json", manifest)
		if errors.Is(populateErr, os.ErrExist) {
			body, err := readPrivate(filepath.Join(repo.path, name, "manifest.json"), 64<<10)
			if err == nil && bytes.Equal(body, manifest) {
				populateErr = nil
			} else {
				populateErr = errFetchChecksum
			}
		}
	}
	closeErr := stage.Close()
	if errors.Is(populateErr, errSnapshotRange) || errors.Is(populateErr, errFetchChecksum) {
		return 0, errors.Join(populateErr, closeErr, repo.root.RemoveAll(name), syncDeliveryDirectory(repo.path))
	}
	return offset, errors.Join(populateErr, closeErr)
}

var errFetchChecksum = errors.New("fetched snapshot checksum mismatch")

func (t SnapshotTransfer) fillFetchPayload(ctx context.Context, stage *os.Root, checksum string, meta SnapshotManifest) (offset int64, retErr error) {
	before, err := stage.Lstat("payload")
	if err != nil && !errors.Is(err, os.ErrNotExist) || err == nil && !privatePayload(before) {
		return 0, errSnapshotTransfer
	}
	file, err := stage.OpenFile("payload", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return 0, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	opened, err := file.Stat()
	if err != nil || !privatePayload(opened) || before != nil && !os.SameFile(before, opened) {
		return 0, errSnapshotTransfer
	}
	offset = opened.Size()
	if offset > meta.Bytes {
		return 0, errFetchChecksum
	}
	if offset < meta.Bytes {
		_, streamErr := t.streamSnapshot(ctx, t.remotePath(checksum, "payload"), meta, offset, file)
		if err := errors.Join(streamErr, file.Sync()); err != nil {
			dir, dirErr := stage.Open(".")
			if dirErr != nil {
				return offset, errors.Join(err, dirErr)
			}
			return offset, errors.Join(err, dir.Sync(), dir.Close())
		}
	}
	if _, err := file.Seek(0, 0); err != nil {
		return offset, err
	}
	if err := verifySnapshot(ctx, file, meta); err != nil {
		if ctx.Err() != nil {
			return offset, ctx.Err()
		}
		return offset, errFetchChecksum
	}
	return offset, nil
}

func privatePayload(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0
}

func DiscardSnapshotFetch(ctx context.Context, profile, checksum string) (retErr error) {
	t, err := loadFetchTransfer(ctx, profile, checksum)
	if err != nil {
		return err
	}
	repo, err := openSnapshotRepository(ctx, t.Repository)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	if repo.lock == nil {
		return errSnapshotRepositoryLock
	}
	if err := repo.root.RemoveAll(fetchStageName(t.BackupID, checksum)); err != nil {
		return err
	}
	return syncDeliveryDirectory(repo.path)
}
