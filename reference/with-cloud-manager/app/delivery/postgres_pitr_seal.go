package delivery

import (
	"context"
	"errors"
	"os"
)

func postgresPITRFullSeal(ctx context.Context, root *os.Root, maxBytes int64) (string, error) {
	if maxBytes <= 0 || maxBytes > 1<<40 {
		return "", errPostgresPITR
	}
	// 保留对停机状态和关键文件的核验，同时把恢复后的数据和冻结 WAL 纳入同一个摘要。
	control, err := postgresPITRSeal(ctx, root)
	if err != nil {
		return "", err
	}
	// 基础备份、WAL 和回放写入分别占用空间，另留归档头开销。
	seal, err := hashPITRBundle(ctx, root, 3*maxBytes+(64<<20), "postgres-pitr-v2", control, "data", "wal")
	if err != nil {
		return "", err
	}
	if _, err := root.Lstat("data/postmaster.pid"); !errors.Is(err, os.ErrNotExist) {
		return "", errors.Join(errPostgresPITR, err)
	}
	return seal, nil
}
