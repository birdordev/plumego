package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

var errRecoveryFileTree = errors.New("restored file tree does not match recovery requirements")

type recoveryFileEntry struct {
	directory bool
	size      int64
	digest    string
}

type recoveryFileTree map[string]recoveryFileEntry

type recoveryFileSpec struct {
	domain      string
	sample      string
	sampleSHA   string
	sampleLimit int64
	validPath   func(string) bool
	mount       workspaceBoundary
}

// digest 对路径、类型、长度及内容封存。时间戳和跨主机的所有权不参与比较。
func (t recoveryFileTree) digest(domain string) (string, error) {
	hash := sha256.New()
	if _, err := hash.Write([]byte(domain + "\x00")); err != nil {
		return "", err
	}
	for _, name := range slices.Sorted(maps.Keys(t)) {
		entry := t[name]
		if _, err := fmt.Fprintf(hash, "%q\x00%t\x00%d\x00%s\n", name, entry.directory, entry.size, entry.digest); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (s recoveryFileSpec) readDirectory(ctx context.Context, data string, remaining int64) (_ string, retErr error) {
	if !canonicalPrivateRecoveryDir(filepath.Dir(data)) || !canonicalPrivateRecoveryDir(data) {
		return "", errRecoveryFileTree
	}
	root, err := os.OpenRoot(data)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if err := s.mount.checkDirectory(root); err != nil {
		return "", err
	}
	tree := make(recoveryFileTree)
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(tree) >= maxSnapshotEntries || !s.validPath(name) {
			return errRecoveryFileTree
		}
		nameOnDisk := filepath.FromSlash(name)
		info, err := root.Lstat(nameOnDisk)
		if err != nil {
			return err
		}
		if info.IsDir() {
			inside, err := s.mount.includes(root, nameOnDisk, info)
			if err != nil || !inside {
				return errors.Join(errRecoveryFileTree, err)
			}
			tree[name] = recoveryFileEntry{directory: true}
			return nil
		}
		if !info.Mode().IsRegular() || info.Size() > remaining {
			return errRecoveryFileTree
		}
		sha, err := s.hashRestoredFile(ctx, root, nameOnDisk, info)
		if err != nil {
			return err
		}
		remaining -= info.Size()
		tree[name] = recoveryFileEntry{size: info.Size(), digest: sha}
		return nil
	})
	if err != nil {
		return "", err
	}
	sample, ok := tree[s.sample]
	if !ok || sample.directory || sample.size > s.sampleLimit || sample.digest != s.sampleSHA {
		return "", errRecoveryFileTree
	}
	return tree.digest(s.domain)
}

func (s recoveryFileSpec) hashRestoredFile(ctx context.Context, root *os.Root, name string, before os.FileInfo) (_ string, retErr error) {
	file, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	opened, err := file.Stat()
	if err != nil || !sameIntegrityNode(before, opened) {
		return "", errors.Join(errRecoveryFileTree, err)
	}
	if err := s.mount.check(file); err != nil {
		return "", err
	}
	_, digest, err := hashIntegrityTreeFile(ctx, name, file, opened)
	if err != nil {
		return "", err
	}
	current, err := root.Lstat(name)
	if err != nil || !sameIntegrityNode(before, current) {
		return "", errors.Join(errRecoveryFileTree, err)
	}
	return digest, nil
}
