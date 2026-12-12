package delivery

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"time"
)

const mysqlBinlogHeaderBytes = 19
const mysqlBinlogXID = 16

func (p MySQLPITRProfile) readCutoff(ctx context.Context, archive string) (time.Time, error) {
	root, err := os.OpenRoot(archive)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = root.Close() }()
	file, err := openWorkspaceReadOnly(root, p.Logs[len(p.Logs)-1].Name)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > p.MaxBytes ||
		p.StopPosition > info.Size() || p.StopPosition < 4+mysqlBinlogHeaderBytes+8 {
		return time.Time{}, errMySQLPITR
	}
	var magic [4]byte
	if _, err := io.ReadFull(file, magic[:]); err != nil || magic != [4]byte{0xfe, 'b', 'i', 'n'} {
		return time.Time{}, errMySQLPITR
	}
	return mysqlBinlogTransactionEnd(ctx, file, p.StopPosition)
}

func mysqlBinlogTransactionEnd(ctx context.Context, file io.ReaderAt, stop int64) (time.Time, error) {
	var header [mysqlBinlogHeaderBytes]byte
	for offset := int64(4); offset+mysqlBinlogHeaderBytes <= stop; {
		if err := ctx.Err(); err != nil {
			return time.Time{}, err
		}
		if _, err := file.ReadAt(header[:], offset); err != nil {
			return time.Time{}, errMySQLPITR
		}
		size := int64(binary.LittleEndian.Uint32(header[9:13]))
		end := offset + size
		if size < mysqlBinlogHeaderBytes || end > stop {
			return time.Time{}, errMySQLPITR
		}
		if end == stop {
			stamp := binary.LittleEndian.Uint32(header[:4])
			if header[4] != mysqlBinlogXID || size < mysqlBinlogHeaderBytes+8 || stamp == 0 ||
				int64(binary.LittleEndian.Uint32(header[13:17])) != stop {
				return time.Time{}, errMySQLPITR
			}
			return time.Unix(int64(stamp), 0).UTC(), nil
		}
		offset = end
	}
	return time.Time{}, errMySQLPITR
}

func (p MySQLPITRProfile) verifyCutoff(ctx context.Context, archive string, approved time.Time) error {
	actual, err := p.readCutoff(ctx, archive)
	if err != nil || !actual.Equal(approved) {
		return errMySQLPITR
	}
	return nil
}

func (p MySQLPITRProfile) planCutoff(ctx context.Context) (time.Time, error) {
	last := p.Logs[len(p.Logs)-1]
	if _, err := copyVerifiedMySQLInput(ctx, filepath.Join(p.LogDirectory, last.Name), last.SHA256,
		&snapshotWriter{ctx: ctx, dst: io.Discard, limit: p.MaxBytes}); err != nil {
		return time.Time{}, err
	}
	return p.readCutoff(ctx, p.LogDirectory)
}
