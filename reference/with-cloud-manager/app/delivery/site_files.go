package delivery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const siteFileLimit = 4 << 20

type FilesProfile struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Root        string `json:"root"`
	Destination string `json:"destination"`
	Source      string `json:"source"`
}

type FileIntent struct {
	Name, Version, SHA256, ArtifactSHA256 string
}

type SiteFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

var errSiteFiles = errors.New("cannot verify the site file or its destination")

func loadSiteFiles(path string) (FilesProfile, error) {
	var profile FilesProfile
	if err := DecodeFile(path, &profile); err != nil {
		return profile, err
	}
	if !namePattern.MatchString(profile.Name) || !versionPattern.MatchString(profile.Version) ||
		privateDirectory(profile.Root) != nil || !fs.ValidPath(profile.Destination) ||
		!validSitePath(profile.Destination) || !safeAbsolute(profile.Source) {
		return FilesProfile{}, errSiteFiles
	}
	return profile, nil
}

func ListSiteFiles(ctx context.Context, profile string) ([]SiteFile, error) {
	spec, err := loadSiteFiles(profile)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(spec.Root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	files := make([]SiteFile, 0)
	count := 0
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if path == "." {
			return nil
		}
		if count++; count > 8192 {
			return errSiteFiles
		}
		if !validSitePath(path) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			files = append(files, SiteFile{Path: path, Size: info.Size()})
		}
		return nil
	})
	return files, err
}

func (p FilesProfile) fileIntent(payload []byte) FileIntent {
	contents, _ := json.Marshal(p)
	artifact := sum([]byte("site-content\x00" + string(contents) + "\x00" + sum(payload)))
	return FileIntent{Name: p.Name, Version: p.Version, ArtifactSHA256: artifact,
		SHA256: sum([]byte("publish\x00" + artifact))}
}

func PlanFilePublish(profile string) (FileIntent, error) {
	p, err := loadSiteFiles(profile)
	if err != nil {
		return FileIntent{}, err
	}
	content, err := readPrivate(p.Source, siteFileLimit)
	if err != nil {
		return FileIntent{}, err
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return FileIntent{}, err
	}
	defer func() { _ = root.Close() }()
	if _, err := root.Lstat(filepath.FromSlash(p.Destination)); !errors.Is(err, os.ErrNotExist) {
		return FileIntent{}, errors.New("site file already exists")
	}
	dir, err := openFileDestination(root, p.Destination)
	if err != nil {
		return FileIntent{}, err
	}
	_ = dir.Close()
	return p.fileIntent(content), nil
}

func PublishSiteFile(ctx context.Context, profile string, approved FileIntent, execute bool, authorize func(context.Context) error) (bool, bool) {
	p, err := loadSiteFiles(profile)
	if err != nil {
		return false, false
	}
	body, err := readPrivate(p.Source, siteFileLimit)
	if err != nil || p.fileIntent(body) != approved {
		return false, false
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return false, false
	}
	defer func() { _ = root.Close() }()
	dir, err := openFileDestination(root, p.Destination)
	if err != nil {
		return false, false
	}
	defer func() { _ = dir.Close() }()
	name := filepath.Base(filepath.FromSlash(p.Destination))
	verify := func() bool {
		actual, err := readSiteDestination(dir, name)
		return err == nil && sum(actual) == sum(body)
	}
	if !execute {
		return verify(), false
	}
	if _, err := dir.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return false, false
	}
	if authorize == nil || authorize(ctx) != nil {
		return false, false
	}
	if err := publishSiteContent(dir, name, body); err != nil {
		return false, true
	}
	return verify(), true
}

func openFileDestination(root *os.Root, destination string) (*os.Root, error) {
	target := filepath.Dir(filepath.FromSlash(destination))
	for path := target; path != "."; path = filepath.Dir(path) {
		info, err := root.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return nil, errSiteFiles
		}
	}
	return root.OpenRoot(target)
}

func readSiteDestination(root *os.Root, name string) (_ []byte, retErr error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > siteFileLimit {
		return nil, errSiteFiles
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	current, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, current) {
		return nil, errSiteFiles
	}
	body, err := io.ReadAll(io.LimitReader(file, siteFileLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > siteFileLimit {
		return nil, errSiteFiles
	}
	return body, nil
}

func publishSiteContent(root *os.Root, name string, data []byte) (retErr error) {
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	temp := ".site-content-" + hex.EncodeToString(key)
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err := root.Remove(temp); err != nil {
			retErr = errors.Join(retErr, err)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := root.Link(temp, name); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
