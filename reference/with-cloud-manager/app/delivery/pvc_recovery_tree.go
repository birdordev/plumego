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

type pvcRecoveryEntry struct {
	directory bool
	size      int64
	digest    string
}

type pvcRecoveryTree map[string]pvcRecoveryEntry

// digest 对路径、类型、长度及内容封存。时间戳和跨主机的所有权不参与比较。
func (t pvcRecoveryTree) digest() (string, error) {
	hash := sha256.New()
	if _, err := hash.Write([]byte("pvc-recovery-tree-v1\x00")); err != nil {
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

func (d pvcRecovery) restoredTreeDigest(ctx context.Context, dir string) (_ string, retErr error) {
	data := filepath.Join(dir, "data")
	if !canonicalPrivateRecoveryDir(dir) || !canonicalPrivateRecoveryDir(data) {
		return "", errPVCFiles
	}
	root, err := os.OpenRoot(data)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if err := d.mount.checkDirectory(root); err != nil {
		return "", err
	}
	tree := make(pvcRecoveryTree)
	remaining := d.plan.PayloadBytes
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(tree) >= maxSnapshotEntries || !validPVCFilePath(name) {
			return errPVCFiles
		}
		nameOnDisk := filepath.FromSlash(name)
		info, err := root.Lstat(nameOnDisk)
		if err != nil {
			return err
		}
		if info.IsDir() {
			inside, err := d.mount.includes(root, nameOnDisk, info)
			if err != nil || !inside {
				return errors.Join(errPVCFiles, err)
			}
			tree[name] = pvcRecoveryEntry{directory: true}
			return nil
		}
		if !info.Mode().IsRegular() || info.Size() > remaining {
			return errPVCFiles
		}
		sha, err := d.hashRestoredFile(ctx, root, nameOnDisk, info)
		if err != nil {
			return err
		}
		remaining -= info.Size()
		tree[name] = pvcRecoveryEntry{size: info.Size(), digest: sha}
		return nil
	})
	if err != nil {
		return "", err
	}
	sample, ok := tree[d.plan.Sample]
	if !ok || sample.directory || sample.size > pvcRecoverySampleLimit || sample.digest != d.plan.SampleSHA256 {
		return "", errPVCFiles
	}
	return tree.digest()
}

func (d pvcRecovery) hashRestoredFile(ctx context.Context, root *os.Root, name string, before os.FileInfo) (_ string, retErr error) {
	file, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	opened, err := file.Stat()
	if err != nil || !sameIntegrityNode(before, opened) {
		return "", errors.Join(errPVCFiles, err)
	}
	if err := d.mount.check(file); err != nil {
		return "", err
	}
	_, digest, err := hashIntegrityTreeFile(ctx, name, file, opened)
	if err != nil {
		return "", err
	}
	current, err := root.Lstat(name)
	if err != nil || !sameIntegrityNode(before, current) {
		return "", errors.Join(errPVCFiles, err)
	}
	return digest, nil
}
