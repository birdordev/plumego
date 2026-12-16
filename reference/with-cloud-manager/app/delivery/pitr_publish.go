package delivery

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func publishPITRStage(ctx context.Context, parent, stage *os.Root, target, receipt string,
	expectedReceipt []byte, expectedSeal string, seal func(context.Context, *os.Root) (string, error),
	authorize func(context.Context) error,
) error {
	info, err := stage.Stat(".")
	if err != nil {
		return err
	}
	if err := authorize(ctx); err != nil {
		return err
	}
	actual, err := seal(ctx, stage)
	if err != nil {
		return err
	}
	if actual != expectedSeal {
		return errors.New("PITR staged recovery seal changed")
	}
	// 完整摘要可能读取大量数据。发布前再次核对租约和审批状态。
	if err := authorize(ctx); err != nil {
		return err
	}
	if err := verifyPITRReceipt(stage, receipt, expectedReceipt); err != nil {
		return err
	}
	name := filepath.Base(stage.Name())
	current, err := parent.Lstat(name)
	if err != nil || !os.SameFile(info, current) || current.Mode().Perm()&0077 != 0 {
		return errors.Join(errors.New("PITR staging directory changed"), err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := renameWorkspaceDirectory(parent, name, parent, target); err != nil {
		if errors.Is(err, errWorkspaceCopyConflict) {
			return os.ErrExist
		}
		return err
	}
	return syncWorkspaceFolder(parent)
}

func verifyPITRReceipt(stage *os.Root, receipt string, expected []byte) (retErr error) {
	file, err := openWorkspaceReadOnly(stage, receipt)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != int64(len(expected)) {
		return errors.New("PITR staged receipt changed")
	}
	actual, err := io.ReadAll(io.LimitReader(file, int64(len(expected))+1))
	if err != nil {
		return err
	}
	current, err := stage.Lstat(receipt)
	if err != nil || !os.SameFile(info, current) || info.Mode() != current.Mode() ||
		!info.ModTime().Equal(current.ModTime()) || !bytes.Equal(actual, expected) {
		return errors.Join(errors.New("PITR staged receipt changed"), err)
	}
	return nil
}
