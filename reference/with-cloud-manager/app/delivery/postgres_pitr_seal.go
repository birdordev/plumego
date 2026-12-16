package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
)

const postgresPITRFullSealFormat = 2

func postgresPITRFullSeal(ctx context.Context, root *os.Root, maxBytes int64) (string, error) {
	if maxBytes <= 0 || maxBytes > 1<<40 {
		return "", errPostgresPITR
	}
	// 保留对停机状态和关键文件的核验，同时把恢复后的数据和冻结 WAL 纳入同一个摘要。
	control, err := postgresPITRSeal(ctx, root)
	if err != nil {
		return "", err
	}
	anchor, err := root.Open(".")
	if err != nil {
		return "", err
	}
	mount, err := detectWorkspaceMount(anchor)
	if err := errors.Join(err, anchor.Close()); err != nil {
		return "", err
	}
	hash := sha256.New()
	// 基础备份与 WAL 各有独立上限，额外空间供恢复写入及归档头使用。
	stream := &snapshotWriter{ctx: ctx, dst: hash, limit: 3*maxBytes + (64 << 20)}
	if _, err := stream.Write([]byte("postgres-pitr-v2\x00" + control + "\x00")); err != nil {
		return "", err
	}
	for _, name := range [...]string{"data", "wal"} {
		if err := hashPostgresPITRDirectory(ctx, root, name, stream, mount); err != nil {
			return "", err
		}
	}
	if _, err := root.Lstat("data/postmaster.pid"); !errors.Is(err, os.ErrNotExist) {
		return "", errors.Join(errPostgresPITR, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func hashPostgresPITRDirectory(ctx context.Context, root *os.Root, name string, dst *snapshotWriter, mount workspaceBoundary) (retErr error) {
	before, err := root.Lstat(name)
	if err != nil || !before.IsDir() || before.Mode().Perm() != 0700 {
		return errors.Join(errPostgresPITR, err)
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	actual, err := dir.Stat(".")
	if err != nil || !sameIntegrityNode(before, actual) {
		return errors.Join(errPostgresPITR, err)
	}
	if err := mount.checkDirectory(dir); err != nil {
		return err
	}
	if err := backupSnapshotTree(ctx, dir, dst, validProjectDataPath, mount); err != nil {
		return err
	}
	after, err := root.Lstat(name)
	if err != nil || !sameIntegrityNode(before, after) {
		return errors.Join(errPostgresPITR, err)
	}
	return nil
}
