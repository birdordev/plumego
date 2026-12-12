package delivery

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

var errMySQLPITR = errors.New("cannot prepare the MySQL binary log recovery range")
var mysqlPITRLogName = regexp.MustCompile(`^([a-zA-Z0-9_-]{1,60})\.([0-9]{6})$`)
var mysqlPITRLegacyAnchor = regexp.MustCompile(`^-- CHANGE MASTER TO MASTER_LOG_FILE='([^']+)', MASTER_LOG_POS=([0-9]+);$`)
var mysqlPITRAnchor = regexp.MustCompile(`^-- CHANGE REPLICATION SOURCE TO SOURCE_LOG_FILE='([^']+)', SOURCE_LOG_POS=([0-9]+);$`)

type MySQLPITRLog struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

type MySQLPITRProfile struct {
	ServerUUID   string         `json:"server_uuid,omitempty"`
	Dump         string         `json:"dump"`
	DumpSHA256   string         `json:"dump_sha256"`
	LogDirectory string         `json:"log_directory"`
	Logs         []MySQLPITRLog `json:"logs"`
	StopPosition int64          `json:"stop_position"`
	Destination  string         `json:"destination"`
	MySQLBinlog  string         `json:"mysqlbinlog"`
	MaxBytes     int64          `json:"max_bytes"`
}

type MySQLPITRReceipt struct {
	Destination  string `json:"destination"`
	StartLog     string `json:"start_log"`
	StartOffset  int64  `json:"start_position"`
	StopLog      string `json:"stop_log"`
	StopPosition int64  `json:"stop_position"`
	SHA256       string `json:"sql_sha256"`
	Bytes        int64  `json:"bytes"`
}

func PrepareMySQLPITR(ctx context.Context, profile string) (MySQLPITRReceipt, error) {
	var p MySQLPITRProfile
	if err := DecodeFile(profile, &p); err != nil {
		return MySQLPITRReceipt{}, err
	}
	if !p.valid() || !p.validManagedArchive() {
		return MySQLPITRReceipt{}, errMySQLPITR
	}
	root, lock, err := lockDeliveryDirectory(ctx, filepath.Dir(p.Destination), errMySQLPITR)
	if err != nil {
		return MySQLPITRReceipt{}, err
	}
	defer func() { _ = errors.Join(lock.Close(), root.Close()) }()
	name := filepath.Base(p.Destination)
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return MySQLPITRReceipt{}, errMySQLPITR
	}
	stage, err := os.MkdirTemp(root.Name(), ".mysql-pitr-")
	if err != nil {
		return MySQLPITRReceipt{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	receipt, err := p.render(ctx, stage, nil)
	if err != nil {
		return MySQLPITRReceipt{}, err
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		return MySQLPITRReceipt{}, err
	}
	stagingRoot, err := os.OpenRoot(stage)
	if err != nil {
		return MySQLPITRReceipt{}, err
	}
	if err := errors.Join(publishSiteContent(stagingRoot, "pitr-receipt.json", data), stagingRoot.Close()); err != nil {
		return MySQLPITRReceipt{}, err
	}
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return MySQLPITRReceipt{}, errMySQLPITR
	}
	if err := root.Rename(filepath.Base(stage), name); err != nil {
		return MySQLPITRReceipt{}, err
	}
	return receipt, syncWorkspaceFolder(root)
}

func (p MySQLPITRProfile) valid() bool {
	if !validUnitPath(p.Dump) || !validUnitPath(p.LogDirectory) || !validUnitPath(p.Destination) || !validUnitPath(p.MySQLBinlog) ||
		!hexDigestPattern.MatchString(p.DumpSHA256) || len(p.Logs) == 0 || len(p.Logs) > 128 ||
		p.MaxBytes <= 0 || p.MaxBytes > 1<<40 || p.StopPosition < 4 ||
		!disjointSnapshotLocations(p.Dump, p.Destination) || !disjointSnapshotLocations(p.LogDirectory, p.Destination) {
		return false
	}
	for _, dir := range []string{filepath.Dir(p.Dump), p.LogDirectory, filepath.Dir(p.Destination)} {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil || real != dir || privateDirectory(dir) != nil {
			return false
		}
	}
	var prefix string
	var sequence int
	for i, log := range p.Logs {
		match := mysqlPITRLogName.FindStringSubmatch(log.Name)
		if len(match) != 3 || !hexDigestPattern.MatchString(log.SHA256) {
			return false
		}
		number, err := strconv.Atoi(match[2])
		if err != nil || number == 0 || i > 0 && (prefix != match[1] || sequence+1 != number) {
			return false
		}
		prefix, sequence = match[1], number
	}
	return true
}

func (p MySQLPITRProfile) validManagedArchive() bool {
	path := filepath.Join(p.LogDirectory, mysqlArchiveMarker)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return p.ServerUUID == ""
	}
	var marker mysqlArchiveIdentity
	if DecodeFile(path, &marker) != nil || !mysqlServerUUID.MatchString(p.ServerUUID) || marker.ServerUUID != p.ServerUUID {
		return false
	}
	prefix, start := mysqlLogNumber(marker.FirstLog)
	firstPrefix, first := mysqlLogNumber(p.Logs[0].Name)
	return start > 0 && prefix == firstPrefix && first >= start
}

func (p MySQLPITRProfile) render(ctx context.Context, stage string, cutoff *time.Time) (receipt MySQLPITRReceipt, retErr error) {
	work, err := os.OpenFile(filepath.Join(stage, "restore.sql"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return receipt, err
	}
	defer func() { retErr = errors.Join(retErr, work.Close()) }()
	digest := sha256.New()
	output := &snapshotWriter{ctx: ctx, dst: io.MultiWriter(work, digest), limit: p.MaxBytes}
	if _, err := copyVerifiedMySQLInput(ctx, p.Dump, p.DumpSHA256, output); err != nil {
		return receipt, err
	}
	if _, err := work.Seek(0, io.SeekStart); err != nil {
		return receipt, err
	}
	first, position, err := findMySQLPITRAnchor(work)
	if err != nil || p.Logs[0].Name != first || len(p.Logs) == 1 && p.StopPosition < position {
		return receipt, errMySQLPITR
	}
	if _, err := work.Seek(0, io.SeekEnd); err != nil {
		return receipt, err
	}
	stop, err := p.decodeLogs(ctx, p.Logs, position, stage, output, cutoff)
	if err != nil {
		return receipt, err
	}
	if err := errors.Join(work.Sync(), syncDeliveryDirectory(stage), ctx.Err()); err != nil {
		return receipt, err
	}
	return MySQLPITRReceipt{Destination: p.Destination, StartLog: first, StartOffset: position, StopLog: stop,
		StopPosition: p.StopPosition, SHA256: hex.EncodeToString(digest.Sum(nil)), Bytes: output.written}, nil
}

func findMySQLPITRAnchor(source io.Reader) (string, int64, error) {
	reader := bufio.NewScanner(io.LimitReader(source, 64<<10))
	for reader.Scan() {
		match := mysqlPITRAnchor.FindStringSubmatch(reader.Text())
		if match == nil {
			match = mysqlPITRLegacyAnchor.FindStringSubmatch(reader.Text())
		}
		if match == nil {
			continue
		}
		offset, err := strconv.ParseInt(match[2], 10, 64)
		if err != nil || offset < 4 {
			return "", 0, errMySQLPITR
		}
		return match[1], offset, nil
	}
	return "", 0, errMySQLPITR
}

func copyVerifiedMySQLInput(ctx context.Context, path, expected string, output io.Writer) (int64, error) {
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return 0, err
	}
	defer func() { _ = dir.Close() }()
	file, err := openWorkspaceReadOnly(dir, filepath.Base(path))
	if err != nil {
		return 0, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return 0, errMySQLPITR
	}
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(output, hash), io.LimitReader(workspaceCopyReader{ctx: ctx, source: file}, info.Size()+1))
	if err != nil || size != info.Size() || hex.EncodeToString(hash.Sum(nil)) != expected {
		return 0, errors.Join(err, errMySQLPITR)
	}
	return size, nil
}

func (p MySQLPITRProfile) decodeLogs(ctx context.Context, logs []MySQLPITRLog, start int64, stage string, output *snapshotWriter, cutoff *time.Time) (string, error) {
	archive, err := os.MkdirTemp(stage, ".logs-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(archive) }()
	paths := make([]string, 0, len(logs))
	var copied int64
	for i, log := range logs {
		path := filepath.Join(archive, log.Name)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", err
		}
		limit := p.MaxBytes - copied
		if limit <= 0 {
			return "", errors.Join(errMySQLPITR, file.Close())
		}
		size, err := copyVerifiedMySQLInput(ctx, filepath.Join(p.LogDirectory, log.Name), log.SHA256, &snapshotWriter{ctx: ctx, dst: file, limit: limit})
		if err := errors.Join(err, file.Close()); err != nil {
			return "", err
		}
		copied += size
		if i == 0 && start > size || i == len(logs)-1 && p.StopPosition > size {
			return "", errMySQLPITR
		}
		paths = append(paths, path)
	}
	if cutoff != nil {
		if err := p.verifyCutoff(ctx, archive, *cutoff); err != nil {
			return "", err
		}
	}
	if _, err := output.Write([]byte("\n")); err != nil {
		return "", err
	}
	args := []string{"--no-defaults", "--verify-binlog-checksum", "--require-row-format", "--skip-gtids",
		"--start-position=" + strconv.FormatInt(start, 10), "--stop-position=" + strconv.FormatInt(p.StopPosition, 10)}
	command := exec.CommandContext(ctx, p.MySQLBinlog, append(args, paths...)...)
	command.Dir = archive
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "TZ=UTC", "TMPDIR=" + archive}
	command.Stdout = output
	if err := command.Run(); err != nil {
		return "", errMySQLPITR
	}
	return logs[len(logs)-1].Name, nil
}
