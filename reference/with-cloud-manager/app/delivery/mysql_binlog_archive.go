package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const mysqlArchiveMarker = ".plumego-mysql-binlog.json"
const mysqlArchiveLimit = 4096
const mysqlArchiveBatch = 16

var (
	errMySQLArchive = errors.New("cannot safely archive the MySQL binary log range")
	mysqlServerUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

type MySQLArchiveProfile struct {
	DataDirectory string `json:"data_directory"`
	LogDirectory  string `json:"log_directory"`
	Archive       string `json:"archive"`
	MySQLBinlog   string `json:"mysqlbinlog"`
	BinlogSHA256  string `json:"mysqlbinlog_sha256"`
	ServerUUID    string `json:"server_uuid"`
	FirstLog      string `json:"first_log"`
}

type MySQLArchiveReceipt struct {
	ServerUUID string                    `json:"server_uuid"`
	ActiveLog  string                    `json:"active_log"`
	NextLog    string                    `json:"next_log"`
	Archived   []DatabaseLogArchiveEntry `json:"archived"`
	CaughtUp   bool                      `json:"caught_up"`
}

type mysqlArchiveIdentity struct {
	ServerUUID string `json:"server_uuid"`
	FirstLog   string `json:"first_log"`
}

func ArchiveMySQLBinlogs(ctx context.Context, profile string) (MySQLArchiveReceipt, error) {
	var p MySQLArchiveProfile
	if err := DecodeFile(profile, &p); err != nil {
		return MySQLArchiveReceipt{}, err
	}
	return p.archive(ctx)
}

func (p MySQLArchiveProfile) archive(ctx context.Context) (MySQLArchiveReceipt, error) {
	prefix, first := mysqlLogNumber(p.FirstLog)
	if first < 1 || !mysqlServerUUID.MatchString(p.ServerUUID) || !validUnitPath(p.MySQLBinlog) ||
		!hexDigestPattern.MatchString(p.BinlogSHA256) || !disjointSnapshotLocations(p.Archive, p.DataDirectory) ||
		!disjointSnapshotLocations(p.Archive, p.LogDirectory) {
		return MySQLArchiveReceipt{}, errMySQLArchive
	}
	for _, name := range []string{p.DataDirectory, p.LogDirectory, p.Archive} {
		if resolved, err := filepath.EvalSymlinks(name); err != nil || resolved != name || privateDirectory(name) != nil {
			return MySQLArchiveReceipt{}, errMySQLArchive
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if err := checkProjectArtifact(ctx, p.MySQLBinlog, p.BinlogSHA256, true); err != nil {
		return MySQLArchiveReceipt{}, errMySQLArchive
	}
	return p.archiveClosedLogs(ctx, prefix, first)
}

func (p MySQLArchiveProfile) archiveClosedLogs(ctx context.Context, prefix string, first int) (_ MySQLArchiveReceipt, retErr error) {
	dst, lock, err := lockDeliveryDirectory(ctx, p.Archive, errMySQLArchive)
	if err != nil {
		return MySQLArchiveReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), dst.Close()) }()
	if err := p.verifySourceUUID(); err != nil {
		return MySQLArchiveReceipt{}, err
	}
	src, err := os.OpenRoot(p.LogDirectory)
	if err != nil {
		return MySQLArchiveReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, src.Close()) }()
	earliest, active, err := readMySQLLogIndex(src, prefix)
	if err != nil {
		return MySQLArchiveReceipt{}, err
	}
	next, err := mysqlArchiveNext(dst, mysqlArchiveIdentity{p.ServerUUID, p.FirstLog}, prefix, first)
	if err != nil || next < earliest || next > active || active-first > mysqlArchiveLimit {
		return MySQLArchiveReceipt{}, errMySQLArchive
	}
	if err := clearPendingDatabaseLog(dst); err != nil {
		return MySQLArchiveReceipt{}, errors.Join(errMySQLArchive, err)
	}
	if next > first && next > earliest {
		name := mysqlLogName(prefix, next-1)
		if err := compareMySQLArchiveTail(ctx, src, dst, name); err != nil {
			return MySQLArchiveReceipt{}, err
		}
	}
	result := MySQLArchiveReceipt{ServerUUID: p.ServerUUID, ActiveLog: mysqlLogName(prefix, active),
		Archived: make([]DatabaseLogArchiveEntry, 0, min(active-next, mysqlArchiveBatch))}
	for stop := min(active, next+mysqlArchiveBatch); next < stop; next++ {
		if err := p.verifySourceUUID(); err != nil {
			return result, err
		}
		entry, err := p.archiveMySQLLog(ctx, src, dst, mysqlLogName(prefix, next))
		if err != nil {
			return result, err
		}
		result.Archived = append(result.Archived, entry)
	}
	if len(result.Archived) == 0 {
		// 上次可能已链接最后一份日志，但尚未把目录项同步到磁盘。
		if err := syncWorkspaceFolder(dst); err != nil {
			return result, err
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	result.NextLog = mysqlLogName(prefix, next)
	result.CaughtUp = next == active
	return result, nil
}

func (p MySQLArchiveProfile) verifySourceUUID() (retErr error) {
	root, err := os.OpenRoot(p.DataDirectory)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	data, err := readMySQLMetadata(root, "auto.cnf", 4096)
	if err != nil {
		return err
	}
	count := 0
	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, _ := strings.Cut(line, "=")
		if strings.TrimSpace(key) == "server-uuid" {
			count++
			if strings.TrimSpace(value) != p.ServerUUID {
				return errMySQLArchive
			}
		}
	}
	if count != 1 {
		return errMySQLArchive
	}
	return nil
}

func readMySQLMetadata(root *os.Root, name string, limit int64) (_ []byte, retErr error) {
	file, info, err := openWorkspaceRegularFile(root, name)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if info.Mode().Perm()&0027 != 0 || info.Size() > limit {
		return nil, errMySQLArchive
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, errMySQLArchive
	}
	return data, nil
}

func mysqlLogNumber(name string) (string, int) {
	match := mysqlPITRLogName.FindStringSubmatch(name)
	if len(match) != 3 {
		return "", 0
	}
	n, err := strconv.Atoi(match[2])
	if err != nil {
		return "", 0
	}
	return match[1], n
}

func mysqlLogName(prefix string, number int) string { return fmt.Sprintf("%s.%06d", prefix, number) }

func readMySQLLogIndex(root *os.Root, prefix string) (int, int, error) {
	raw, err := readMySQLMetadata(root, prefix+".index", 1<<20)
	if err != nil || len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return 0, 0, errMySQLArchive
	}
	first, previous := 0, 0
	for line := range strings.SplitSeq(strings.TrimSuffix(string(raw), "\n"), "\n") {
		name := filepath.Base(line)
		if line != name && line != "./"+name && line != filepath.Join(root.Name(), name) {
			return 0, 0, errMySQLArchive
		}
		base, sequence := mysqlLogNumber(name)
		if base != prefix || sequence < 1 || previous != 0 && sequence != previous+1 {
			return 0, 0, errMySQLArchive
		}
		if first == 0 {
			first = sequence
		}
		previous = sequence
	}
	return first, previous, nil
}

func mysqlArchiveNext(root *os.Root, identity mysqlArchiveIdentity, prefix string, first int) (int, error) {
	file, err := root.Open(".")
	if err != nil {
		return 0, err
	}
	limit := mysqlArchiveLimit + databaseLogTemporaryAllowance + 2
	names, err := file.Readdirnames(limit)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return 0, err
	}
	var numbers []int
	bound := false
	for _, name := range names {
		switch {
		case name == mysqlArchiveMarker:
			bound = true
		case isDatabaseLogPending(name):
			info, err := root.Lstat(name)
			if err != nil || !privateDatabaseLog(info) {
				return 0, errors.Join(errMySQLArchive, err)
			}
		default:
			base, seq := mysqlLogNumber(name)
			info, err := root.Lstat(name)
			if base != prefix || seq < first || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
				return 0, errMySQLArchive
			}
			numbers = append(numbers, seq)
		}
	}
	if len(names) >= limit || len(numbers) > mysqlArchiveLimit {
		return 0, errMySQLArchive
	}
	if bound {
		raw, err := readSiteDestination(root, mysqlArchiveMarker)
		var current mysqlArchiveIdentity
		if err != nil || decodeSiteJSON(raw, &current) != nil || current != identity {
			return 0, errMySQLArchive
		}
	} else {
		if len(names) != 0 {
			return 0, errMySQLArchive
		}
		raw, err := json.Marshal(identity)
		if err != nil {
			return 0, err
		}
		if err := publishSiteContent(root, mysqlArchiveMarker, raw); err != nil {
			return 0, err
		}
	}
	slices.Sort(numbers)
	for i, number := range numbers {
		if number != first+i {
			return 0, errMySQLArchive
		}
	}
	return first + len(numbers), nil
}

func compareMySQLArchiveTail(ctx context.Context, src, archive *os.Root, name string) (retErr error) {
	file, info, err := openWorkspaceRegularFile(src, name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	target, targetInfo, err := openWorkspaceRegularFile(archive, name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, target.Close()) }()
	if info.Size() <= 4 || info.Size() != targetInfo.Size() {
		return errMySQLArchive
	}
	expected, err := digestDatabaseLog(ctx, target, targetInfo.Size())
	if err != nil {
		return err
	}
	if err := streamWorkspaceCopy(ctx, io.Discard, file, info, expected); err != nil {
		return errors.Join(errMySQLArchive, err)
	}
	if err := target.Sync(); err != nil {
		return err
	}
	current, err := archive.Lstat(name)
	if err != nil || !sameIntegrityNode(targetInfo, current) {
		return errors.Join(errMySQLArchive, err)
	}
	return nil
}

func (p MySQLArchiveProfile) archiveMySQLLog(ctx context.Context, src, dst *os.Root, name string) (_ DatabaseLogArchiveEntry, retErr error) {
	file, info, err := openWorkspaceRegularFile(src, name)
	if err != nil {
		return DatabaseLogArchiveEntry{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if info.Size() <= 4 || info.Mode().Perm()&0027 != 0 {
		return DatabaseLogArchiveEntry{}, errMySQLArchive
	}
	verify := func(staged *os.File) error {
		cmd := exec.CommandContext(ctx, p.MySQLBinlog, "--no-defaults", "--verify-binlog-checksum", "-")
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "TZ=UTC"}
		cmd.Stdin = staged
		if err := cmd.Run(); err != nil {
			return errMySQLArchive
		}
		return nil
	}
	return archiveDatabaseLogFile(ctx, dst, name, file, info, verify)
}
