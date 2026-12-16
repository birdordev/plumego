package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const postgresArchiveMarker = ".plumego-postgres-wal.json"

var (
	postgresSegmentName = regexp.MustCompile(`^[0-9A-F]{24}$`)
	postgresArchiveMeta = regexp.MustCompile(`^([0-9A-F]{8}\.history|[0-9A-F]{24}\.[0-9A-F]{8}\.backup)$`)
	errPostgresArchive  = errors.New("cannot safely archive the PostgreSQL WAL file")
)

type PostgresArchiveProfile struct {
	DataDirectory string `json:"data_directory"`
	Archive       string `json:"archive"`
	ControlData   string `json:"pg_controldata"`
	SystemID      string `json:"system_identifier"`
}

type PostgresArchiveReceipt DatabaseLogArchiveEntry

type postgresArchiveIdentity struct {
	SystemID     string `json:"system_identifier"`
	SegmentBytes int64  `json:"segment_bytes"`
}

func ArchivePostgresWAL(ctx context.Context, profile, name string) (_ PostgresArchiveReceipt, retErr error) {
	var p PostgresArchiveProfile
	if err := DecodeFile(profile, &p); err != nil {
		return PostgresArchiveReceipt{}, err
	}
	segment := postgresSegmentName.MatchString(name)
	if (!segment && !postgresArchiveMeta.MatchString(name)) || !validUnitPath(p.DataDirectory) ||
		!validUnitPath(p.Archive) || !validUnitPath(p.ControlData) || privateDirectory(p.DataDirectory) != nil ||
		!disjointSnapshotLocations(p.Archive, p.DataDirectory) {
		return PostgresArchiveReceipt{}, errPostgresArchive
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	identity, err := p.readIdentity(ctx)
	if err != nil {
		return PostgresArchiveReceipt{}, err
	}
	source, err := os.OpenRoot(p.DataDirectory)
	if err != nil {
		return PostgresArchiveReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, source.Close()) }()
	if !postgresWALCompleted(source, name) {
		return PostgresArchiveReceipt{}, errPostgresArchive
	}
	file, info, err := openWorkspaceRegularFile(source, "pg_wal/"+name)
	if err != nil {
		return PostgresArchiveReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if info.Mode().Perm()&0077 != 0 || info.Size() <= 0 || segment && info.Size() != identity.SegmentBytes || !segment && info.Size() > 64<<10 {
		return PostgresArchiveReceipt{}, errPostgresArchive
	}
	archive, lock, err := lockDeliveryDirectory(ctx, p.Archive, errPostgresArchive)
	if err != nil {
		return PostgresArchiveReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), archive.Close()) }()
	if err := bindPostgresArchive(archive, identity); err != nil {
		return PostgresArchiveReceipt{}, err
	}
	if err := clearPendingDatabaseLog(archive); err != nil {
		return PostgresArchiveReceipt{}, errors.Join(errPostgresArchive, err)
	}
	receipt, err := archiveDatabaseLogFile(ctx, archive, name, file, info, nil)
	if errors.Is(err, errDatabaseLogArchive) {
		return PostgresArchiveReceipt{}, errors.Join(errPostgresArchive, err)
	}
	return PostgresArchiveReceipt(receipt), err
}

func postgresWALCompleted(source *os.Root, name string) bool {
	for _, status := range []string{".ready", ".done"} {
		if info, err := source.Lstat("pg_wal/archive_status/" + name + status); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func (p PostgresArchiveProfile) readIdentity(ctx context.Context) (postgresArchiveIdentity, error) {
	cmd := exec.CommandContext(ctx, p.ControlData, p.DataDirectory)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil || len(out) > 64<<10 {
		return postgresArchiveIdentity{}, errPostgresArchive
	}
	var identity postgresArchiveIdentity
	for line := range strings.SplitSeq(string(out), "\n") {
		label, value, _ := strings.Cut(line, ":")
		switch label {
		case "Database system identifier":
			identity.SystemID = strings.TrimSpace(value)
		case "Bytes per WAL segment":
			identity.SegmentBytes, _ = strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		}
	}
	if identity.SystemID != p.SystemID || !identity.valid() {
		return postgresArchiveIdentity{}, errPostgresArchive
	}
	return identity, nil
}

func (p postgresArchiveIdentity) valid() bool {
	id, err := strconv.ParseUint(p.SystemID, 10, 64)
	return err == nil && id != 0 && strconv.FormatUint(id, 10) == p.SystemID &&
		p.SegmentBytes >= 1<<20 && p.SegmentBytes <= 1<<30 && p.SegmentBytes&(p.SegmentBytes-1) == 0
}

func bindPostgresArchive(archive *os.Root, expected postgresArchiveIdentity) error {
	if _, err := archive.Lstat(postgresArchiveMarker); errors.Is(err, os.ErrNotExist) {
		dir, err := archive.Open(".")
		if err != nil {
			return err
		}
		names, readErr := dir.Readdirnames(1)
		if closeErr := dir.Close(); closeErr != nil || !errors.Is(readErr, io.EOF) || len(names) != 0 {
			return errPostgresArchive
		}
		body, err := json.Marshal(expected)
		if err != nil {
			return err
		}
		return publishSiteContent(archive, postgresArchiveMarker, body)
	}
	data, err := readSiteDestination(archive, postgresArchiveMarker)
	var identity postgresArchiveIdentity
	if err != nil || decodeSiteJSON(data, &identity) != nil || identity != expected {
		return errPostgresArchive
	}
	return nil
}

func verifyPostgresArchiveIdentity(archive string, manifest []byte) error {
	path := filepath.Join(archive, postgresArchiveMarker)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var identity postgresArchiveIdentity
	var metadata struct {
		SystemID uint64 `json:"System-Identifier"`
	}
	if DecodeFile(path, &identity) != nil || !identity.valid() || json.Unmarshal(manifest, &metadata) != nil ||
		metadata.SystemID == 0 || strconv.FormatUint(metadata.SystemID, 10) != identity.SystemID {
		return errPostgresArchive
	}
	return nil
}
