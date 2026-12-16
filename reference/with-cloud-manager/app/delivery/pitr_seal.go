package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
)

const pitrFullSealFormat = 2

var errPITRSealDirectory = errors.New("PITR seal requires a stable private directory")

// hashPITRBundle 把既有关键文件摘要与指定目录的完整内容绑定在同一个摘要中。
func hashPITRBundle(ctx context.Context, root *os.Root, limit int64, domain, control string, directories ...string) (string, error) {
	anchor, err := root.Open(".")
	if err != nil {
		return "", err
	}
	mount, err := detectWorkspaceMount(anchor)
	if err := errors.Join(err, anchor.Close()); err != nil {
		return "", err
	}
	hash := sha256.New()
	stream := &snapshotWriter{ctx: ctx, dst: hash, limit: limit}
	if _, err := stream.Write([]byte(domain + "\x00" + control + "\x00")); err != nil {
		return "", err
	}
	for _, name := range directories {
		if err := hashPITRDirectory(ctx, root, name, stream, mount); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func hashPITRDirectory(ctx context.Context, root *os.Root, name string, dst *snapshotWriter, mount workspaceBoundary) (retErr error) {
	before, err := root.Lstat(name)
	if err != nil || !before.IsDir() || before.Mode().Perm() != 0700 {
		return errors.Join(errPITRSealDirectory, err)
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	actual, err := dir.Stat(".")
	if err != nil || !sameIntegrityNode(before, actual) {
		return errors.Join(errPITRSealDirectory, err)
	}
	if err := mount.checkDirectory(dir); err != nil {
		return err
	}
	if err := backupSnapshotTree(ctx, dir, dst, validProjectDataPath, mount); err != nil {
		return err
	}
	after, err := root.Lstat(name)
	if err != nil || !sameIntegrityNode(before, after) {
		return errors.Join(errPITRSealDirectory, err)
	}
	return nil
}
