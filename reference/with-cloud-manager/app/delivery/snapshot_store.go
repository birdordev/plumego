package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const maxSnapshotBytes int64 = 64 << 30

type SnapshotManifest struct {
	Version                  int       `json:"format_version"`
	ID                       string    `json:"id"`
	Engine                   string    `json:"engine"`
	EngineID                 string    `json:"engine_id,omitempty"`
	ProjectDataTreeSHA256    string    `json:"project_data_tree_sha256,omitempty"`
	ProjectDataIntentSHA256  string    `json:"project_data_intent_sha256,omitempty"`
	Source                   string    `json:"source"`
	Image                    string    `json:"image,omitempty"`
	Database                 string    `json:"database,omitempty"`
	AdmissionArchiveDatabase string    `json:"admission_archive_database,omitempty"`
	Bytes                    int64     `json:"bytes"`
	SHA256                   string    `json:"sha256"`
	CreatedAt                time.Time `json:"created_at"`
}

type snapshotWriter struct {
	ctx     context.Context
	dst     io.Writer
	written int64
	limit   int64
}

func (w *snapshotWriter) Write(b []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	limit := w.limit
	if limit == 0 {
		limit = maxSnapshotBytes
	}
	if int64(len(b)) > limit-w.written {
		return 0, errSnapshotQuota
	}
	size, err := w.dst.Write(b)
	w.written += int64(size)
	return size, err
}

func writeSnapshot(ctx context.Context, root string, meta SnapshotManifest, write func(io.Writer) error) (_ SnapshotManifest, retErr error) {
	if !namePattern.MatchString(meta.ID) {
		return SnapshotManifest{}, errors.New("invalid snapshot destination")
	}
	repo, err := openSnapshotRepository(ctx, root)
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	return repo.writeSnapshot(ctx, meta, write)
}

func (repo *snapshotRepository) writeSnapshot(ctx context.Context, meta SnapshotManifest, write func(io.Writer) error) (_ SnapshotManifest, retErr error) {
	if !namePattern.MatchString(meta.ID) {
		return SnapshotManifest{}, errors.New("invalid snapshot destination")
	}
	limit, err := repo.reserve(ctx, meta.ID, "")
	if err != nil {
		return SnapshotManifest{}, err
	}
	stage, err := os.MkdirTemp(repo.path, ".snapshot-")
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	file, err := os.OpenFile(filepath.Join(stage, "payload"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return SnapshotManifest{}, err
	}
	hash := sha256.New()
	stream := &snapshotWriter{ctx: ctx, dst: io.MultiWriter(file, hash), limit: limit}
	if err := write(stream); err != nil {
		return SnapshotManifest{}, errors.Join(err, file.Close())
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return SnapshotManifest{}, err
	}
	if stream.written == 0 {
		return SnapshotManifest{}, errors.New("empty snapshot")
	}
	meta.Version, meta.Bytes, meta.SHA256, meta.CreatedAt = 1, stream.written, hex.EncodeToString(hash.Sum(nil)), time.Now().UTC()
	doc, err := json.Marshal(meta)
	if err != nil {
		return SnapshotManifest{}, err
	}
	if err := writeBundleFile(filepath.Join(stage, "manifest.json"), doc); err != nil {
		return SnapshotManifest{}, err
	}
	if err := repo.publish(ctx, filepath.Base(stage), meta.ID); err != nil {
		return SnapshotManifest{}, err
	}
	return meta, nil
}

func publishSnapshotDirectory(stage, destination string) (retErr error) {
	if err := syncDeliveryDirectory(stage); err != nil {
		return err
	}
	lock := destination + ".lock"
	if err := os.Mkdir(lock, 0700); err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, os.Remove(lock)) }()
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return errors.New("snapshot destination is already in use")
	}
	if err := os.Rename(stage, destination); err != nil {
		return err
	}
	return syncDeliveryDirectory(filepath.Dir(destination))
}

func openSnapshot(root, id string) (SnapshotManifest, *os.File, error) {
	var meta SnapshotManifest
	if !namePattern.MatchString(id) || privateDirectory(root) != nil {
		return meta, nil, errors.New("invalid snapshot")
	}
	dir := filepath.Join(root, id)
	if privateDirectory(dir) != nil || DecodeFile(filepath.Join(dir, "manifest.json"), &meta) != nil ||
		meta.Version != 1 || meta.ID != id || !hexDigestPattern.MatchString(meta.SHA256) || meta.Bytes <= 0 || meta.Bytes > maxSnapshotBytes ||
		meta.CreatedAt.IsZero() {
		return meta, nil, errors.New("invalid snapshot manifest")
	}
	path := filepath.Join(dir, "payload")
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 || before.Size() != meta.Bytes {
		return meta, nil, errors.New("invalid snapshot payload")
	}
	file, err := os.Open(path)
	if err != nil {
		return meta, nil, err
	}
	after, err := file.Stat()
	if err != nil || !os.SameFile(before, after) || after.Size() != meta.Bytes {
		return meta, nil, errors.Join(errors.New("snapshot payload changed"), err, file.Close())
	}
	return meta, file, nil
}

func verifySnapshot(ctx context.Context, file *os.File, manifest SnapshotManifest) error {
	hash := sha256.New()
	stream := &snapshotWriter{ctx: ctx, dst: hash}
	n, err := io.Copy(stream, io.LimitReader(file, manifest.Bytes+1))
	if err != nil {
		return err
	}
	if n != manifest.Bytes || hex.EncodeToString(hash.Sum(nil)) != manifest.SHA256 {
		return errors.New("snapshot checksum mismatch")
	}
	_, err = file.Seek(0, io.SeekStart)
	return err
}
