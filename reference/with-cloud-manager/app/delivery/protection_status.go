package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	protectionRunning       = "running"
	protectionComplete      = "complete"
	protectionCaptureFailed = "capture_failed"
	protectionRemoteFailed  = "remote_failed"
	protectionSnapshotCount = "snapshot_count"
	protectionSnapshotBytes = "snapshot_bytes"
)

var errProtectionStatus = errors.New("cannot verify the private protection status")

type RemoteVerification string

const (
	RemoteManifestVerified RemoteVerification = "manifest"
	RemotePayloadVerified  RemoteVerification = "payload"
)

type ProtectionStatus struct {
	Version               int                `json:"version"`
	Schedule              string             `json:"schedule"`
	Source                string             `json:"source"`
	RemoteRequired        bool               `json:"remote_required"`
	RequireRemoteReadback bool               `json:"require_remote_readback,omitempty"`
	NextDue               time.Time          `json:"next_due"`
	Current               ProtectionAttempt  `json:"current"`
	LastSuccess           *ProtectionAttempt `json:"last_success,omitempty"`
}

type ProtectionAttempt struct {
	QuotaLimit         string                  `json:"quota_limit,omitempty"`
	Slot               time.Time               `json:"slot"`
	StartedAt          time.Time               `json:"started_at"`
	FinishedAt         *time.Time              `json:"finished_at,omitempty"`
	State              string                  `json:"state"`
	BackupID           string                  `json:"backup_id,omitempty"`
	RemoteSHA256       string                  `json:"remote_sha256,omitempty"`
	RemoteVerification RemoteVerification      `json:"remote_verification,omitempty"`
	RecoveryPoint      *ScheduledRecoveryPoint `json:"recovery_point,omitempty"`
}

// ReadProtectionStatus 读取站点定时器的最近一次尝试及最近一次成功回执。
func ReadProtectionStatus(path string) (ProtectionStatus, error) {
	var report ProtectionStatus
	if !safeAbsolute(path) {
		return report, errProtectionStatus
	}
	if _, err := os.Lstat(path); err != nil {
		return report, err
	}
	if err := DecodeFile(path, &report); err != nil {
		return ProtectionStatus{}, err
	}
	if !report.Valid() {
		return ProtectionStatus{}, errProtectionStatus
	}
	return report, nil
}

func (r ProtectionStatus) Valid() bool {
	if r.Version != 1 || !namePattern.MatchString(r.Schedule) || len(r.Schedule) > 45 ||
		!supportedProtectionSource(r.Source) || !r.validAttempt(r.Current) ||
		(r.RequireRemoteReadback && (!r.RemoteRequired ||
			r.Current.State == protectionComplete && r.Current.RemoteVerification != RemotePayloadVerified)) ||
		!r.NextDue.After(r.Current.Slot) || r.NextDue.Sub(r.Current.Slot) > 74*time.Hour {
		return false
	}
	if r.LastSuccess == nil {
		return r.Current.State != protectionComplete
	}
	last := *r.LastSuccess
	return last.State == protectionComplete && !last.Slot.After(r.Current.Slot) &&
		!last.StartedAt.After(r.Current.StartedAt) && r.validAttempt(last) &&
		(r.Current.State != protectionComplete || sameProtectionAttempt(r.Current, last))
}

func (r ProtectionStatus) validAttempt(a ProtectionAttempt) bool {
	if a.QuotaLimit != "" && (a.State != protectionCaptureFailed ||
		a.QuotaLimit != protectionSnapshotCount && a.QuotaLimit != protectionSnapshotBytes) {
		return false
	}
	if a.Slot.IsZero() || a.StartedAt.Before(a.Slot) || a.FinishedAt != nil && a.FinishedAt.Before(a.StartedAt) ||
		a.BackupID != "" && (!namePattern.MatchString(a.BackupID) || !strings.HasPrefix(a.BackupID, r.Schedule+"-")) {
		return false
	}
	if point := a.RecoveryPoint; point != nil && (r.Source != siteRecoveryBundleEngine || a.BackupID == "" ||
		!namePattern.MatchString(point.ID) || !hexDigestPattern.MatchString(point.SHA256) ||
		point.WindowStart.IsZero() || point.WindowEnd.Before(point.WindowStart) || point.WindowEnd.After(a.Slot)) {
		return false
	}
	if a.RemoteVerification != "" && (!r.RemoteRequired || a.State != protectionComplete ||
		a.RemoteVerification != RemoteManifestVerified && a.RemoteVerification != RemotePayloadVerified) {
		return false
	}
	switch a.State {
	case protectionRunning:
		return a.FinishedAt == nil && a.BackupID == "" && a.RemoteSHA256 == ""
	case protectionComplete:
		return a.FinishedAt != nil && a.BackupID != "" &&
			(r.Source != siteRecoveryBundleEngine || a.RecoveryPoint != nil) &&
			(r.RemoteRequired && hexDigestPattern.MatchString(a.RemoteSHA256) || !r.RemoteRequired && a.RemoteSHA256 == "")
	case protectionCaptureFailed:
		return a.FinishedAt != nil && a.BackupID == "" && a.RemoteSHA256 == ""
	case protectionRemoteFailed:
		return r.RemoteRequired && a.FinishedAt != nil && a.BackupID != "" && a.RemoteSHA256 == ""
	default:
		return false
	}
}

func sameProtectionAttempt(a, b ProtectionAttempt) bool {
	if !a.Slot.Equal(b.Slot) || !a.StartedAt.Equal(b.StartedAt) || !a.FinishedAt.Equal(*b.FinishedAt) ||
		a.BackupID != b.BackupID || a.RemoteSHA256 != b.RemoteSHA256 || a.RemoteVerification != b.RemoteVerification {
		return false
	}
	if a.RecoveryPoint == nil || b.RecoveryPoint == nil {
		return a.RecoveryPoint == nil && b.RecoveryPoint == nil
	}
	return *a.RecoveryPoint == *b.RecoveryPoint
}

func (s ProtectionSchedule) recordedTick(ctx context.Context, slot, now time.Time) (_ ProtectionTick, retErr error) {
	parent := filepath.Dir(s.StatusFile)
	name := filepath.Base(s.StatusFile)
	base, ok := strings.CutSuffix(name, ".json")
	if !safeAbsolute(s.StatusFile) || privateDirectory(parent) != nil || !ok || base != s.Name {
		return ProtectionTick{}, errProtectionStatus
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return ProtectionTick{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	lock, err := lockDeliveryFile(ctx, root, protectionLockName(name), errProtectionStatus)
	if err != nil {
		return ProtectionTick{}, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close()) }()
	report := ProtectionStatus{Version: 1, Schedule: s.Name, Source: s.Source, RemoteRequired: s.TransferProfile != "",
		RequireRemoteReadback: s.VerifyRemoteOnReplay,
		NextDue:               nextProtectionSlot(slot).UTC()}
	if old, err := ReadProtectionStatus(s.StatusFile); err == nil {
		if old.Schedule != report.Schedule || old.Source != report.Source || old.RemoteRequired != report.RemoteRequired ||
			old.Current.Slot.After(slot) || old.Current.StartedAt.After(now) {
			return ProtectionTick{}, errProtectionStatus
		}
		report.LastSuccess = old.LastSuccess
		if report.RemoteRequired && slot.Equal(old.Current.Slot) &&
			(old.RequireRemoteReadback || old.Current.State != protectionComplete) {
			report.RequireRemoteReadback = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ProtectionTick{}, err
	}
	report.Current = ProtectionAttempt{Slot: slot.UTC(), StartedAt: now.UTC(), State: protectionRunning}
	if err := writeProtectionStatus(root, name, report); err != nil {
		return ProtectionTick{}, err
	}
	s.VerifyRemoteOnReplay = report.RequireRemoteReadback
	tick, runErr := s.runTick(ctx, slot)
	finish := time.Now().UTC()
	if finish.Before(now) {
		finish = now.UTC()
	}
	report.Current.FinishedAt = &finish
	report.Current.State = protectionCaptureFailed
	if tick.Snapshot != nil {
		report.Current.BackupID = tick.Snapshot.ID
		report.Current.RecoveryPoint = tick.RecoveryPoint
		if report.RemoteRequired && tick.Remote == nil {
			report.Current.State = protectionRemoteFailed
		}
	}
	if runErr == nil {
		report.Current.State = protectionComplete
		if tick.Remote != nil {
			report.Current.RemoteSHA256 = tick.Remote.ManifestSHA256
			report.Current.RemoteVerification = tick.RemoteVerification
		}
		last := report.Current
		report.LastSuccess = &last
	} else if report.Current.State == protectionCaptureFailed {
		report.Current.BackupID, report.Current.RecoveryPoint = "", nil
		switch {
		case errors.Is(runErr, errSnapshotCount):
			report.Current.QuotaLimit = protectionSnapshotCount
		case errors.Is(runErr, errSnapshotQuota):
			report.Current.QuotaLimit = protectionSnapshotBytes
		}
	}
	return tick, errors.Join(runErr, writeProtectionStatus(root, name, report))
}

func nextProtectionSlot(slot time.Time) time.Time {
	for offset := 1; offset <= 3; offset++ {
		date := slot.AddDate(0, 0, offset)
		candidate := time.Date(date.Year(), date.Month(), date.Day(), slot.Hour(), slot.Minute(), 0, 0, slot.Location())
		if candidate.After(slot) && candidate.Hour() == slot.Hour() && candidate.Minute() == slot.Minute() {
			return candidate
		}
	}
	return time.Time{}
}

func writeProtectionStatus(root *os.Root, name string, report ProtectionStatus) error {
	if !report.Valid() {
		return errProtectionStatus
	}
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	return replaceProtectionStatus(root, name, data)
}

func replaceProtectionStatus(root *os.Root, name string, data []byte) (retErr error) {
	stage := "." + name + ".pending"
	if err := root.Remove(stage); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := publishSiteContent(root, stage, data); err != nil {
		return err
	}
	defer func() {
		if err := root.Remove(stage); err != nil && !errors.Is(err, os.ErrNotExist) {
			retErr = errors.Join(retErr, err)
		}
	}()
	if err := root.Rename(stage, name); err != nil {
		return err
	}
	return syncWorkspaceFolder(root)
}
