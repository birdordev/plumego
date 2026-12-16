package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"
)

var errPostgresWALHealth = errors.New("PostgreSQL WAL archive health is unavailable or invalid")

// PostgresWALHealth describes archive progress observed on one local PostgreSQL instance.
type PostgresWALHealth struct {
	State          string     `json:"state"`
	CheckedAt      time.Time  `json:"checked_at"`
	LastArchivedAt *time.Time `json:"last_archived_at,omitempty"`
	LastFailedAt   *time.Time `json:"last_failed_at,omitempty"`
	OldestPending  *time.Time `json:"oldest_pending_at,omitempty"`
	PendingFiles   int64      `json:"pending_files"`
}

type postgresWALObservation struct {
	PostgresWALHealth
	Enabled      bool   `json:"enabled"`
	DataDir      string `json:"data_directory"`
	SystemID     string `json:"system_id"`
	SegmentBytes int64  `json:"segment_bytes"`
	LastFile     string `json:"last_file"`
}

const postgresWALHealthQuery = `
SELECT pg_catalog.json_build_object(
    'enabled', (pg_catalog.current_setting('archive_mode') = 'always' OR
        (pg_catalog.current_setting('archive_mode') = 'on' AND NOT pg_catalog.pg_is_in_recovery()))
        AND (pg_catalog.current_setting('archive_command') <> '' OR
            COALESCE(pg_catalog.current_setting('archive_library', true), '') <> ''),
    'data_directory', pg_catalog.current_setting('data_directory'),
    'system_id', control.system_identifier::text,
    'segment_bytes', init.bytes_per_wal_segment,
    'last_file', archiver.last_archived_wal,
    'last_archived_at', archiver.last_archived_time,
    'last_failed_at', archiver.last_failed_time,
    'oldest_pending_at', pending.oldest,
    'pending_files', pending.total
)
FROM pg_catalog.pg_stat_archiver AS archiver
CROSS JOIN pg_catalog.pg_control_system() AS control
CROSS JOIN pg_catalog.pg_control_init() AS init
CROSS JOIN LATERAL (
    SELECT min(modification) AS oldest, count(*) AS total
    FROM pg_catalog.pg_ls_archive_statusdir()
    WHERE name ~ '^([0-9A-F]{24}([.][0-9A-F]{8}[.]backup)?|[0-9A-F]{8}[.]history)[.]ready$'
) AS pending
`

// ReadPostgresWALHealth observes the local server through an explicit Unix socket
// and verifies that the last reported success is present in the configured archive.
func ReadPostgresWALHealth(ctx context.Context, profile, psql, socket string, port int, maxBacklog time.Duration) (_ PostgresWALHealth, retErr error) {
	var p PostgresArchiveProfile
	if err := DecodeFile(profile, &p); err != nil {
		return PostgresWALHealth{}, err
	}
	if !safeAbsolute(psql) || !validUnitPath(socket) || !validUnitPath(p.DataDirectory) ||
		!validUnitPath(p.Archive) || !disjointSnapshotLocations(p.Archive, p.DataDirectory) ||
		port < 1 || port > 65535 || maxBacklog <= 0 {
		return PostgresWALHealth{}, fmt.Errorf("%w: invalid probe configuration", errPostgresWALHealth)
	}
	if err := privateDirectory(p.Archive); err != nil {
		return PostgresWALHealth{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, psql, "--no-psqlrc", "--no-password", "--quiet", "--tuples-only", "--no-align",
		"--set=ON_ERROR_STOP=1", "--host", socket, "--port", strconv.Itoa(port), "--dbname", "postgres", "--command", postgresWALHealthQuery)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C", "PGTZ=UTC",
		"PGOPTIONS=-c default_transaction_read_only=on -c statement_timeout=5000 -c search_path=pg_catalog"}
	output, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && ctx.Err() == nil {
			return PostgresWALHealth{}, fmt.Errorf("%w: database probe exited with status %d", errPostgresWALHealth, exit.ExitCode())
		}
		return PostgresWALHealth{}, errors.Join(fmt.Errorf("%w: cannot execute database probe", errPostgresWALHealth), ctx.Err())
	}
	var sample postgresWALObservation
	if len(output) > 8192 || decodeSiteJSON(output, &sample) != nil {
		return PostgresWALHealth{}, fmt.Errorf("%w: malformed database observation", errPostgresWALHealth)
	}
	identity := postgresArchiveIdentity{SystemID: sample.SystemID, SegmentBytes: sample.SegmentBytes}
	if !identity.valid() || identity.SystemID != p.SystemID || sample.DataDir != p.DataDirectory {
		return PostgresWALHealth{}, fmt.Errorf("%w: database identity does not match the archive profile", errPostgresWALHealth)
	}
	archive, err := os.OpenRoot(p.Archive)
	if err != nil {
		return PostgresWALHealth{}, err
	}
	defer func() { retErr = errors.Join(retErr, archive.Close()) }()
	sample.CheckedAt = time.Now().UTC()
	sample.State, err = sample.state(archive, identity, maxBacklog)
	return sample.PostgresWALHealth, err
}

func (s postgresWALObservation) state(archive *os.Root, identity postgresArchiveIdentity, maxBacklog time.Duration) (string, error) {
	if s.PendingFiles < 0 || (s.PendingFiles > 0) != (s.OldestPending != nil) ||
		(s.LastArchivedAt != nil) != (s.LastFile != "") {
		return "", errPostgresWALHealth
	}
	for _, date := range []*time.Time{s.OldestPending, s.LastArchivedAt, s.LastFailedAt} {
		if date != nil && (date.IsZero() || date.After(s.CheckedAt)) {
			return "", errPostgresWALHealth
		}
	}
	if !s.Enabled {
		return "disabled", nil
	}
	if s.LastFailedAt != nil && (s.LastArchivedAt == nil || !s.LastFailedAt.Before(*s.LastArchivedAt)) {
		return "failed", nil
	}
	if s.OldestPending != nil && s.CheckedAt.Sub(*s.OldestPending) >= maxBacklog {
		return "lagging", nil
	}
	if s.LastArchivedAt == nil {
		return "awaiting_archive", nil
	}
	verified, err := verifyPostgresWALObservation(archive, identity, s.LastFile)
	if err != nil {
		return "", err
	}
	if !verified {
		return "archive_unverified", nil
	}
	if s.PendingFiles > 0 {
		return "backlog", nil
	}
	return "healthy", nil
}

func verifyPostgresWALObservation(archive *os.Root, expected postgresArchiveIdentity, name string) (bool, error) {
	data, err := readSiteDestination(archive, postgresArchiveMarker)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var identity postgresArchiveIdentity
	if decodeSiteJSON(data, &identity) != nil || identity != expected {
		return false, errPostgresWALHealth
	}
	segment := postgresSegmentName.MatchString(name)
	if !segment && !postgresArchiveMeta.MatchString(name) {
		return false, errPostgresWALHealth
	}
	info, err := archive.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 &&
		info.Size() > 0 && (segment && info.Size() == expected.SegmentBytes || !segment && info.Size() <= 64<<10), nil
}
