package delivery

import (
	"context"
	"errors"
	"os"
)

func mysqlPITRFullSeal(ctx context.Context, root *os.Root, maxBytes int64) (string, error) {
	if maxBytes <= 0 || maxBytes > 1<<40 {
		return "", errMySQLPITR
	}
	control, err := mysqlPITRSeal(ctx, root)
	if err != nil {
		return "", err
	}
	// 将 InnoDB 系统数据与回放后扩展的数据页计入独立的读入预算。
	seal, err := hashPITRBundle(ctx, root, 3*maxBytes+(256<<20), "mysql-pitr-v2", control, "data")
	if err != nil {
		return "", err
	}
	if _, err := root.Lstat("socket/mysql.pid"); !errors.Is(err, os.ErrNotExist) {
		return "", errors.Join(errMySQLPITR, err)
	}
	return seal, nil
}
