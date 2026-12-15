package localruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

func openCrossPoolDevice(group string, row thinLVReport, size int64, writable bool) (*os.File, error) {
	_, sysPath, err := verifyThinKernelDevice(row, "", size)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(sysPath)
	if err != nil {
		return nil, err
	}
	readOnly := blockAttribute(root, "ro")
	if err := root.Close(); err != nil {
		return nil, err
	}
	if writable && readOnly != "0" || !writable && readOnly != "1" {
		return nil, ErrConflict
	}
	flags := os.O_RDONLY | syscall.O_NONBLOCK
	if writable {
		flags = os.O_RDWR | syscall.O_EXCL | syscall.O_NONBLOCK
	}
	file, err := os.OpenFile("/dev/"+group+"/"+row.Name, flags, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	number := linuxDeviceNumber(uint64(info.Sys().(*syscall.Stat_t).Rdev))
	if info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 || number != row.Major+":"+row.Minor {
		return nil, errors.Join(ErrConflict, file.Close())
	}
	observed, err := file.Seek(0, io.SeekEnd)
	if err != nil || observed != size {
		return nil, errors.Join(ErrConflict, err, file.Close())
	}
	return file, nil
}

type writableBlockCopy interface {
	io.ReaderAt
	io.WriterAt
	Sync() error
}

func copyAndVerifyThinBlocks(ctx context.Context, source io.ReaderAt, dest writableBlockCopy, size int64) error {
	const window = 1 << 20
	buf, zeros := make([]byte, window), make([]byte, window)
	sourceHash := sha256.New()
	for offset := int64(0); offset < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk := buf[:min(int64(window), size-offset)]
		if n, err := source.ReadAt(chunk, offset); err != nil || n != len(chunk) {
			return errors.Join(io.ErrUnexpectedEOF, err)
		}
		if _, err := sourceHash.Write(chunk); err != nil {
			return err
		}
		if !bytes.Equal(chunk, zeros[:len(chunk)]) {
			if n, err := dest.WriteAt(chunk, offset); err != nil || n != len(chunk) {
				return errors.Join(io.ErrShortWrite, err)
			}
		}
		offset += int64(len(chunk))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := dest.Sync(); err != nil {
		return err
	}
	destHash := sha256.New()
	for offset := int64(0); offset < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk := buf[:min(int64(window), size-offset)]
		if n, err := dest.ReadAt(chunk, offset); err != nil || n != len(chunk) {
			return errors.Join(io.ErrUnexpectedEOF, err)
		}
		if _, err := destHash.Write(chunk); err != nil {
			return err
		}
		offset += int64(len(chunk))
	}
	if !bytes.Equal(sourceHash.Sum(nil), destHash.Sum(nil)) {
		return fmt.Errorf("cross-pool block readback mismatch: %w", ErrConflict)
	}
	return nil
}
