package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const mysqlArchiveStatusName = "status.json"

var errMySQLArchiveStatus = errors.New("MySQL binary log archive status is unavailable or invalid")

type MySQLArchiveHealth struct {
	Health         string    `json:"health,omitempty"`
	State          string    `json:"state"`
	CheckedAt      time.Time `json:"checked_at"`
	LastCaughtUpAt time.Time `json:"last_caught_up_at,omitzero"`
	BacklogSince   time.Time `json:"backlog_since,omitzero"`
	PendingLogs    int       `json:"pending_logs"`
}

type mysqlArchiveStatus struct {
	MySQLArchiveHealth
	Generation string `json:"generation"`
}

func ArchiveMySQLBinlogsWithStatus(ctx context.Context, profile, statusDirectory string) (_ MySQLArchiveReceipt, retErr error) {
	var p MySQLArchiveProfile
	if err := DecodeFile(profile, &p); err != nil {
		return MySQLArchiveReceipt{}, err
	}
	generation, err := p.statusGeneration(statusDirectory)
	if err != nil {
		return MySQLArchiveReceipt{}, err
	}
	root, lock, err := lockDeliveryDirectory(ctx, statusDirectory, errMySQLArchiveStatus)
	if err != nil {
		return MySQLArchiveReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), root.Close()) }()
	status, err := readMySQLArchiveStatus(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return MySQLArchiveReceipt{}, err
	}
	if errors.Is(err, os.ErrNotExist) {
		status = mysqlArchiveStatus{Generation: generation}
	} else if status.Generation != generation {
		return MySQLArchiveReceipt{}, errMySQLArchiveStatus
	}
	started := time.Now().UTC()
	if status.CheckedAt.After(started) {
		return MySQLArchiveReceipt{}, errMySQLArchiveStatus
	}
	receipt, archiveErr := p.archive(ctx)
	status.record(receipt, archiveErr, started, time.Now().UTC())
	return receipt, errors.Join(archiveErr, writeMySQLArchiveStatus(root, status))
}

func ReadMySQLArchiveHealth(profile, statusDirectory string, now time.Time, maxAge, maxBacklog time.Duration) (_ MySQLArchiveHealth, retErr error) {
	var p MySQLArchiveProfile
	if err := DecodeFile(profile, &p); err != nil {
		return MySQLArchiveHealth{}, err
	}
	generation, err := p.statusGeneration(statusDirectory)
	if err != nil || maxAge <= 0 || maxBacklog <= 0 || now.IsZero() {
		return MySQLArchiveHealth{}, errors.Join(errMySQLArchiveStatus, err)
	}
	root, err := os.OpenRoot(statusDirectory)
	if err != nil {
		return MySQLArchiveHealth{}, errors.Join(errMySQLArchiveStatus, err)
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	status, err := readMySQLArchiveStatus(root)
	if err != nil || status.Generation != generation {
		return MySQLArchiveHealth{}, errors.Join(errMySQLArchiveStatus, err)
	}
	status.Health = "healthy"
	switch {
	case status.CheckedAt.After(now) || now.Sub(status.CheckedAt) >= maxAge:
		status.Health = "stale"
	case status.State == "failed":
		status.Health = "failed"
	case status.State == "backlog" && now.Sub(status.BacklogSince) >= maxBacklog:
		status.Health = "lagging"
	}
	return status.MySQLArchiveHealth, nil
}

func (p MySQLArchiveProfile) statusGeneration(directory string) (string, error) {
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil || resolved != directory || privateDirectory(directory) != nil {
		return "", errors.Join(errMySQLArchiveStatus, err)
	}
	for _, source := range []string{p.Archive, p.LogDirectory, p.DataDirectory} {
		if !safeAbsolute(source) || !disjointSnapshotLocations(resolved, source) {
			return "", errMySQLArchiveStatus
		}
		if canonical, err := filepath.EvalSymlinks(source); err == nil && !disjointSnapshotLocations(resolved, canonical) {
			return "", errMySQLArchiveStatus
		}
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return sum(append([]byte("mysql-binlog-status-v1\x00"), payload...)), nil
}

func (s *mysqlArchiveStatus) record(receipt MySQLArchiveReceipt, archiveErr error, started, finished time.Time) {
	s.CheckedAt = finished
	s.PendingLogs = 0
	switch {
	case archiveErr != nil:
		s.State = "failed"
	case receipt.CaughtUp:
		s.State, s.LastCaughtUpAt, s.BacklogSince = "caught_up", finished, time.Time{}
	default:
		s.State = "backlog"
		if s.BacklogSince.IsZero() {
			s.BacklogSince = started
		}
		_, active := mysqlLogNumber(receipt.ActiveLog)
		_, next := mysqlLogNumber(receipt.NextLog)
		s.PendingLogs = active - next
	}
}

func (s mysqlArchiveStatus) valid() bool {
	return hexDigestPattern.MatchString(s.Generation) && s.Health == "" && s.validProgress()
}

func (s MySQLArchiveHealth) Valid() bool {
	if !s.validProgress() {
		return false
	}
	switch s.Health {
	case "healthy":
		return s.State == "caught_up" || s.State == "backlog"
	case "failed":
		return s.State == "failed"
	case "lagging":
		return s.State == "backlog"
	case "stale":
		return true
	default:
		return false
	}
}

func (s MySQLArchiveHealth) validProgress() bool {
	if s.CheckedAt.IsZero() || s.LastCaughtUpAt.After(s.CheckedAt) || s.BacklogSince.After(s.CheckedAt) ||
		(!s.BacklogSince.IsZero() && s.BacklogSince.Before(s.LastCaughtUpAt)) {
		return false
	}
	switch s.State {
	case "caught_up":
		return s.LastCaughtUpAt.Equal(s.CheckedAt) && s.BacklogSince.IsZero() && s.PendingLogs == 0
	case "backlog":
		return !s.BacklogSince.IsZero() && s.PendingLogs > 0 && s.PendingLogs <= mysqlArchiveLimit
	case "failed":
		return s.PendingLogs == 0
	default:
		return false
	}
}

func readMySQLArchiveStatus(root *os.Root) (mysqlArchiveStatus, error) {
	var status mysqlArchiveStatus
	data, err := readMySQLMetadata(root, mysqlArchiveStatusName, 4096)
	if err != nil {
		return status, err
	}
	if err := decodeSiteJSON(data, &status); err != nil || !status.valid() {
		return mysqlArchiveStatus{}, errors.Join(errMySQLArchiveStatus, err)
	}
	return status, nil
}

func writeMySQLArchiveStatus(root *os.Root, state mysqlArchiveStatus) error {
	if !state.valid() {
		return errMySQLArchiveStatus
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return replaceProtectionStatus(root, mysqlArchiveStatusName, raw)
}
