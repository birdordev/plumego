package delivery

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode"
)

type projectRuntimeLink struct {
	name   string
	target string
}

func validProjectRuntimePath(name string) bool {
	if name == "." || !fs.ValidPath(name) || len(name) > 1024 || strings.Count(name, "/") >= 32 ||
		strings.ContainsRune(name, '\\') || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	return true
}

func (p ProjectRuntimeInstallProfile) extract(ctx context.Context, root *os.Root) (retErr error) {
	file, size, err := p.openArchive()
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	hash := sha256.New()
	raw := &io.LimitedReader{R: file, N: size + 1}
	source := bufio.NewReader(io.TeeReader(raw, hash))
	data, err := gzip.NewReader(source)
	if err != nil {
		return errProjectRuntime
	}
	defer func() { retErr = errors.Join(retErr, data.Close()) }()
	data.Multistream(false)
	expanded := &io.LimitedReader{R: workspaceCopyReader{ctx: ctx, source: data}, N: projectRuntimeMaxTree + 1}
	if err := p.extractTar(ctx, root, tar.NewReader(expanded)); err != nil {
		return err
	}
	if err := verifyRuntimeTarEnd(ctx, expanded); err != nil {
		return err
	}
	if _, err := source.Peek(1); err != io.EOF || raw.N != 1 || hex.EncodeToString(hash.Sum(nil)) != p.ArchiveSHA {
		return errProjectRuntime
	}
	return nil
}

func (p ProjectRuntimeInstallProfile) extractTar(ctx context.Context, root *os.Root, archive *tar.Reader) error {
	seen := make(map[string]struct{})
	var links []projectRuntimeLink
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil || len(seen) >= projectRuntimeMaxEntries {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errProjectRuntime
		}
		name, err := p.archiveName(entry)
		if _, exists := seen[name]; err != nil || exists {
			return errProjectRuntime
		}
		seen[name] = struct{}{}
		if name == "." {
			continue
		}
		if err := root.MkdirAll(path.Dir(name), 0755); err != nil {
			return errProjectRuntime
		}
		switch entry.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0755); err != nil {
				return errProjectRuntime
			}
		case tar.TypeReg:
			if err := writeProjectRuntimeFile(ctx, root, name, entry, archive); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if !validRuntimeSymlink(name, entry.Linkname) {
				return errProjectRuntime
			}
			links = append(links, projectRuntimeLink{name: name, target: entry.Linkname})
		default:
			return errProjectRuntime
		}
	}
	for _, link := range links {
		if err := root.Symlink(link.target, link.name); err != nil {
			return errProjectRuntime
		}
	}
	return nil
}

func (p ProjectRuntimeInstallProfile) archiveName(entry *tar.Header) (string, error) {
	if entry.Size < 0 || entry.Size > projectRuntimeMaxTree || entry.Mode&07000 != 0 {
		return "", errProjectRuntime
	}
	for key := range entry.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") {
			return "", errProjectRuntime
		}
	}
	name := strings.TrimPrefix(strings.TrimSuffix(entry.Name, "/"), "./")
	if name == "." || p.Prefix != "" && name == p.Prefix {
		if entry.Typeflag != tar.TypeDir {
			return "", errProjectRuntime
		}
		return ".", nil
	}
	if p.Prefix != "" {
		var matched bool
		name, matched = strings.CutPrefix(name, p.Prefix+"/")
		if !matched {
			return "", errProjectRuntime
		}
	}
	if !validProjectRuntimePath(name) {
		return "", errProjectRuntime
	}
	return name, nil
}

func validRuntimeSymlink(name, target string) bool {
	if target == "" || path.IsAbs(target) || len(target) > 1024 || strings.ContainsRune(target, '\\') ||
		strings.ContainsFunc(target, unicode.IsControl) {
		return false
	}
	resolved := path.Join(path.Dir(name), target)
	return resolved == "." || validProjectRuntimePath(resolved)
}

func writeProjectRuntimeFile(ctx context.Context, root *os.Root, name string, entry *tar.Header, src io.Reader) error {
	mode := fs.FileMode(0644)
	if entry.Mode&0111 != 0 {
		mode = 0755
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return errProjectRuntime
	}
	stream := &snapshotWriter{ctx: ctx, dst: file, limit: projectRuntimeMaxTree}
	n, err := io.Copy(stream, src)
	if err != nil || n != entry.Size {
		return errors.Join(errProjectRuntime, file.Close())
	}
	return errors.Join(file.Chmod(mode), file.Sync(), file.Close())
}

func verifyRuntimeTarEnd(ctx context.Context, expanded *io.LimitedReader) error {
	var buffer [4096]byte
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := expanded.Read(buffer[:])
		for _, value := range buffer[:n] {
			if value != 0 {
				return errProjectRuntime
			}
		}
		if err == io.EOF && expanded.N > 0 {
			return nil
		}
		if err != nil {
			return errProjectRuntime
		}
	}
}

type projectRuntimeTreeEntry struct {
	Path   string
	Mode   fs.FileMode
	Digest string
	Link   string
}

func hashProjectRuntimeTree(ctx context.Context, root *os.Root, binary string, stage bool) (string, string, error) {
	hash := sha256.New()
	entries := json.NewEncoder(hash)
	var directories []string
	var executable string
	left, capacity := projectRuntimeMaxEntries+1, int64(projectRuntimeMaxTree)
	err := fs.WalkDir(root.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil || left == 0 {
			return errProjectRuntime
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		left--
		info, err := entry.Info()
		if err != nil || !lnmpRootOwned(info) || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
			return errProjectRuntime
		}
		record := projectRuntimeTreeEntry{Path: rel, Mode: info.Mode()}
		switch {
		case entry.IsDir():
			if stage {
				if err := root.Chmod(rel, 0755); err != nil {
					return errProjectRuntime
				}
				directories = append(directories, rel)
				record.Mode = os.ModeDir | 0755
			}
			if record.Mode.Perm() != 0755 {
				return errProjectRuntime
			}
		case entry.Type() == os.ModeSymlink:
			link, err := root.Readlink(rel)
			if err != nil || !validRuntimeSymlink(rel, link) {
				return errProjectRuntime
			}
			if _, err := root.Stat(rel); err != nil {
				return errProjectRuntime
			}
			record.Link = link
		case entry.Type().IsRegular():
			if info.Mode().Perm() != 0644 && info.Mode().Perm() != 0755 || info.Size() > capacity {
				return errProjectRuntime
			}
			capacity -= info.Size()
			digest, err := hashProjectRuntimeFile(ctx, root, rel, info.Size())
			if err != nil {
				return err
			}
			record.Digest = digest
			if rel == binary {
				executable = digest
			}
		default:
			return errProjectRuntime
		}
		return entries.Encode(record)
	})
	if err != nil || executable == "" {
		return "", "", errors.Join(errProjectRuntime, err)
	}
	for i := len(directories) - 1; i >= 0; i-- {
		dir, err := root.Open(directories[i])
		if err != nil {
			return "", "", err
		}
		if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
			return "", "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), executable, nil
}

func hashProjectRuntimeFile(ctx context.Context, root *os.Root, name string, size int64) (string, error) {
	file, err := root.Open(name)
	if err != nil {
		return "", errProjectRuntime
	}
	hash := sha256.New()
	stream := &snapshotWriter{ctx: ctx, dst: hash, limit: projectRuntimeMaxTree}
	n, err := io.Copy(stream, io.LimitReader(file, size+1))
	if err := errors.Join(err, file.Close()); err != nil || n != size {
		return "", errProjectRuntime
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
