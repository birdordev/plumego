package delivery

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

type FilesBackupProfile struct {
	Name       string `json:"name"`
	Root       string `json:"root"`
	Repository string `json:"repository"`
	BackupID   string `json:"backup_id"`
}

const maxSnapshotEntries = 100000

func loadFilesBackup(path string) (FilesBackupProfile, error) {
	var p FilesBackupProfile
	if err := DecodeFile(path, &p); err != nil {
		return p, err
	}
	if !namePattern.MatchString(p.Name) || !namePattern.MatchString(p.BackupID) || (p.Root != "" && !safeAbsolute(p.Root)) ||
		privateDirectory(p.Repository) != nil || (p.Root != "" && !disjointSnapshotLocations(p.Root, p.Repository)) {
		return FilesBackupProfile{}, errors.New("invalid file backup profile")
	}
	return p, nil
}

func disjointSnapshotLocations(first, second string) bool {
	inside := func(value, root string) bool {
		for path := value; ; path = filepath.Dir(path) {
			if path == root {
				return true
			}
			if path == filepath.Dir(path) {
				return false
			}
		}
	}
	return !inside(first, second) && !inside(second, first)
}

func BackupWebsiteFiles(ctx context.Context, profile string) (SnapshotManifest, error) {
	p, err := loadFilesBackup(profile)
	if err != nil {
		return SnapshotManifest{}, err
	}
	return p.backup(ctx)
}

func (p FilesBackupProfile) backup(ctx context.Context) (SnapshotManifest, error) {
	if err := privateDirectory(p.Root); err != nil {
		return SnapshotManifest{}, err
	}
	realSource, err := filepath.EvalSymlinks(p.Root)
	if err != nil {
		return SnapshotManifest{}, err
	}
	realRepository, err := filepath.EvalSymlinks(p.Repository)
	if err != nil || !disjointSnapshotLocations(realSource, realRepository) {
		return SnapshotManifest{}, errors.New("backup repository overlaps the website root")
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { _ = root.Close() }()
	return writeSnapshot(ctx, p.Repository, SnapshotManifest{ID: p.BackupID, Engine: "website-files", Source: p.Name}, func(dst io.Writer) error {
		return backupSnapshotTree(ctx, root, dst, validSitePath, "")
	})
}

func backupSnapshotTree(ctx context.Context, root *os.Root, dst io.Writer, validPath func(string) bool, mount workspaceBoundary) error {
	archive := tar.NewWriter(dst)
	count := 0
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) (retErr error) {
		if err != nil || name == "." {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		count++
		if count > maxSnapshotEntries || !validPath(name) {
			return errors.New("unsupported website backup entry")
		}
		info, err := root.Lstat(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return errors.New("website backup accepts directories and regular files")
		}
		if mount != "" && info.IsDir() {
			included, err := mount.includes(root, filepath.FromSlash(name), info)
			if err != nil || !included {
				return errWorkspaceMountBoundary
			}
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = name
		header.Uid, header.Gid = 0, 0
		header.Mode = int64(info.Mode().Perm()) & 0755
		if err := archive.WriteHeader(header); err != nil || info.IsDir() {
			return err
		}
		open := root.Open
		if mount != "" {
			open = func(path string) (*os.File, error) { return openWorkspaceReadOnly(root, path) }
		}
		file, err := open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, file.Close()) }()
		actual, err := file.Stat()
		if err != nil || !os.SameFile(info, actual) || actual.Size() != info.Size() || mount.check(file) != nil {
			return errors.New("site file changed during backup")
		}
		if _, err := io.CopyN(archive, file, info.Size()); err != nil {
			return err
		}
		after, err := file.Stat()
		if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
			return errors.New("site file changed during backup")
		}
		return nil
	})
	if err != nil {
		return err
	}
	return archive.Close()
}

// RestoreWebsiteFiles stages and verifies a snapshot before publishing a new directory.
func RestoreWebsiteFiles(ctx context.Context, profile, destination string) error {
	p, err := loadFilesBackup(profile)
	if err != nil {
		return err
	}
	parent := filepath.Dir(destination)
	if !safeAbsolute(destination) || privateDirectory(parent) != nil || !namePattern.MatchString(filepath.Base(destination)) ||
		(p.Root != "" && !disjointSnapshotLocations(destination, p.Root)) || !disjointSnapshotLocations(destination, p.Repository) {
		return errors.New("restore requires a new protected website directory")
	}
	return restoreFileSnapshot(ctx, p.Repository, p.BackupID, destination, validSitePath, func(meta SnapshotManifest) bool {
		return meta.Engine == "website-files" && meta.Source == p.Name
	}, nil)
}

func restoreFileSnapshot(ctx context.Context, repository, id, destination string, validPath func(string) bool,
	matches func(SnapshotManifest) bool, beforePublish func() error,
) (retErr error) {
	parent := filepath.Dir(destination)
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return errors.New("restore destination already exists")
	}
	meta, src, err := openSnapshot(repository, id)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, src.Close()) }()
	if !matches(meta) {
		return errors.New("snapshot does not match the website")
	}
	stage, err := os.MkdirTemp(parent, ".website-restore-")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	hash := sha256.New()
	readback := &snapshotWriter{ctx: ctx, dst: hash}
	stream := io.TeeReader(io.LimitReader(src, meta.Bytes+1), readback)
	restoreErr := extractSnapshotTree(ctx, root, stream, validPath)
	if err := errors.Join(restoreErr, root.Close()); err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, stream); err != nil || readback.written != meta.Bytes ||
		hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return errors.New("website snapshot checksum mismatch")
	}
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return err
		}
	}
	return publishSnapshotDirectory(stage, destination)
}

func extractSnapshotTree(ctx context.Context, root *os.Root, src io.Reader, validPath func(string) bool) error {
	return walkSnapshotArchive(ctx, src, validPath, func(header *tar.Header, archive io.Reader) error {
		path := filepath.FromSlash(header.Name)
		switch header.Typeflag {
		case tar.TypeDir:
			return root.Mkdir(path, 0700)
		case tar.TypeReg:
			return restoreWebsiteFile(root, path, header, archive)
		default:
			return errors.New("unsupported website archive entry")
		}
	})
}

func walkSnapshotArchive(ctx context.Context, src io.Reader, validPath func(string) bool, visit func(*tar.Header, io.Reader) error) error {
	archive := tar.NewReader(src)
	for count := 0; ; count++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := archive.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if count >= maxSnapshotEntries || !fs.ValidPath(header.Name) || !validPath(header.Name) {
			return errors.New("invalid website archive path")
		}
		if err := visit(header, archive); err != nil {
			return err
		}
	}
}

func restoreWebsiteFile(root *os.Root, path string, head *tar.Header, src io.Reader) error {
	mode := os.FileMode(head.Mode) & 0755
	file, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode|0600)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(file, src, head.Size); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if !head.ModTime.IsZero() {
		if err := root.Chtimes(path, time.Now(), head.ModTime); err != nil {
			return err
		}
	}
	return nil
}
