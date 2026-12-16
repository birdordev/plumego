package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
	_ "time/tzdata"
)

type ProtectionSchedule struct {
	Name                 string `json:"name"`
	Timezone             string `json:"timezone"`
	At                   string `json:"at"`
	Missed               string `json:"missed"`
	Source               string `json:"source"`
	SourceProfile        string `json:"source_profile"`
	TransferProfile      string `json:"transfer_profile,omitempty"`
	VerifyRemoteOnReplay bool   `json:"verify_remote_on_replay,omitempty"`
	StatusFile           string `json:"status_file,omitempty"`
}

type ProtectionTick struct {
	State              string                   `json:"state"`
	Slot               *time.Time               `json:"slot,omitempty"`
	Snapshot           *SnapshotManifest        `json:"snapshot,omitempty"`
	Remote             *SnapshotTransferReceipt `json:"remote,omitempty"`
	RemoteVerification RemoteVerification       `json:"remote_verification,omitempty"`
	RecoveryPoint      *ScheduledRecoveryPoint  `json:"recovery_point,omitempty"`
}

type scheduledSnapshotSource struct {
	backup                   func(context.Context) (SnapshotManifest, error)
	repository               string
	name                     string
	engineID                 string
	database                 string
	admissionArchiveDatabase string
	siteRecovery             *siteRecoveryProtectionSource
}

func (s ProtectionSchedule) latestSlot(now time.Time) (time.Time, error) {
	if !namePattern.MatchString(s.Name) || len(s.Name) > 45 || len(s.Timezone) > 80 || s.Timezone == "Local" ||
		(s.Missed != "latest" && s.Missed != "skip") || !safeAbsolute(s.SourceProfile) ||
		(s.TransferProfile != "" && !safeAbsolute(s.TransferProfile)) ||
		(s.VerifyRemoteOnReplay && s.TransferProfile == "") {
		return time.Time{}, errors.New("invalid backup schedule")
	}
	location, err := time.LoadLocation(s.Timezone)
	clock, clockErr := time.Parse("15:04", s.At)
	if err != nil || clockErr != nil || clock.Format("15:04") != s.At || s.Timezone == "" {
		return time.Time{}, errors.New("invalid backup time")
	}
	local := now.In(location)
	for lookback := 0; lookback < 3; lookback++ {
		date := local.AddDate(0, 0, -lookback)
		slot := time.Date(date.Year(), date.Month(), date.Day(), clock.Hour(), clock.Minute(), 0, 0, location)
		if slot.Hour() != clock.Hour() || slot.Minute() != clock.Minute() || slot.After(now) {
			continue
		}
		if s.Missed == "skip" && now.Sub(slot) >= 5*time.Minute {
			return time.Time{}, nil
		}
		return slot, nil
	}
	return time.Time{}, nil
}

func RunProtectionTick(ctx context.Context, path string, now time.Time) (ProtectionTick, error) {
	var spec ProtectionSchedule
	if err := DecodeFile(path, &spec); err != nil {
		return ProtectionTick{}, err
	}
	if !supportedProtectionSource(spec.Source) {
		return ProtectionTick{}, errors.New("unsupported scheduled backup source")
	}
	slot, err := spec.latestSlot(now)
	if err != nil {
		return ProtectionTick{}, err
	}
	if slot.IsZero() {
		return ProtectionTick{State: "not_due"}, nil
	}
	if spec.StatusFile != "" {
		if spec.StatusFile == path || spec.StatusFile == spec.SourceProfile || spec.StatusFile == spec.TransferProfile {
			return ProtectionTick{}, errProtectionStatus
		}
		return spec.recordedTick(ctx, slot, now)
	}
	return spec.runTick(ctx, slot)
}

func supportedProtectionSource(source string) bool {
	switch source {
	case "website-files", "mysql", "postgresql", "redis", "valkey", "clickhouse", pvcFilesEngine, panelSnapshotEngine, siteRecoveryBundleEngine:
		return true
	default:
		return false
	}
}

// ProtectionMonitoringWindow 从站点计划推导已启用的应执行时段和下一计划时间。
func ProtectionMonitoringWindow(path, schedule, statusFile string, activeAt, now time.Time) (expected, next time.Time, err error) {
	var spec ProtectionSchedule
	if err := DecodeFile(path, &spec); err != nil {
		return time.Time{}, time.Time{}, err
	}
	if spec.Name != schedule || spec.StatusFile != statusFile || activeAt.IsZero() || !supportedProtectionSource(spec.Source) {
		return time.Time{}, time.Time{}, errProtectionStatus
	}
	// 执行器的跳过策略不会改变计划本身的截止时间。
	spec.Missed = "latest"
	reference := now
	if activeAt.After(now) {
		reference = activeAt.Add(-time.Nanosecond)
	}
	slot, err := spec.latestSlot(reference)
	if err != nil || slot.IsZero() {
		return time.Time{}, time.Time{}, errors.Join(errProtectionStatus, err)
	}
	next = nextProtectionSlot(slot)
	if next.IsZero() {
		return time.Time{}, time.Time{}, errProtectionStatus
	}
	if !slot.Before(activeAt) && !slot.After(now) {
		expected = slot.UTC()
	}
	return expected, next.UTC(), nil
}

func (spec ProtectionSchedule) runTick(ctx context.Context, slot time.Time) (_ ProtectionTick, retErr error) {
	id := spec.Name + "-" + slot.Format("20060102")
	source, err := spec.snapshotSource(id, slot)
	if err != nil {
		return ProtectionTick{}, err
	}
	tick := ProtectionTick{Slot: &slot}
	if _, err := os.Lstat(filepath.Join(source.repository, id)); errors.Is(err, os.ErrNotExist) {
		snapshot, err := source.backup(ctx)
		if err != nil && !errors.Is(err, errSnapshotExists) {
			return tick, err
		}
		if err == nil {
			tick.Snapshot = &snapshot
			tick.State = "created"
		}
	} else if err != nil {
		return tick, err
	}
	if tick.Snapshot == nil || source.siteRecovery != nil {
		meta, file, err := openSnapshot(source.repository, id)
		if err != nil {
			return tick, err
		}
		defer func() { retErr = errors.Join(retErr, file.Close()) }()
		if meta.Engine != spec.Source || meta.Source != source.name || source.database != "" && meta.Database != source.database ||
			source.engineID != "" && meta.EngineID != source.engineID ||
			meta.AdmissionArchiveDatabase != source.admissionArchiveDatabase {
			return tick, errors.New("existing scheduled snapshot failed verification")
		}
		if tick.Snapshot == nil {
			if err := verifySnapshot(ctx, file, meta); err != nil {
				return tick, err
			}
		} else if meta != *tick.Snapshot {
			return tick, errSnapshotTransfer
		}
		if source.siteRecovery != nil {
			point, err := source.siteRecovery.readScheduledPoint(file, meta, slot)
			if err != nil {
				return tick, err
			}
			tick.RecoveryPoint = &point
		}
		if tick.Snapshot == nil {
			tick.Snapshot = &meta
			tick.State = "reused"
		}
	}
	if spec.TransferProfile != "" {
		transfer, err := loadSnapshotTransfer(ctx, spec.TransferProfile, true, false)
		if err != nil {
			return tick, err
		}
		if transfer.Repository != source.repository {
			return tick, errors.New("scheduled transfer repository differs from the backup repository")
		}
		transfer.BackupID = id
		publication, err := scheduledTransfer(ctx, transfer, *tick.Snapshot, spec.VerifyRemoteOnReplay)
		if err != nil {
			return tick, err
		}
		tick.Remote = &publication.receipt
		tick.RemoteVerification = publication.verification
	}
	return tick, nil
}

func (s ProtectionSchedule) snapshotSource(id string, slot time.Time) (scheduledSnapshotSource, error) {
	if s.Source == pvcFilesEngine {
		return loadScheduledPVCSource(s.SourceProfile, id)
	}
	if s.Source == siteRecoveryBundleEngine {
		var source siteRecoveryProtectionSource
		if err := DecodeFile(s.SourceProfile, &source); err != nil {
			return scheduledSnapshotSource{}, err
		}
		if !source.valid() {
			return scheduledSnapshotSource{}, errSiteRecoverySchedule
		}
		return scheduledSnapshotSource{repository: source.Repository, name: source.Site, siteRecovery: &source,
			backup: func(ctx context.Context) (SnapshotManifest, error) { return source.backup(ctx, id, slot) }}, nil
	}
	if s.Source == panelSnapshotEngine {
		profile, err := loadPanelSnapshotProfile(s.SourceProfile)
		if err != nil {
			return scheduledSnapshotSource{}, err
		}
		profile.BackupID = id
		return scheduledSnapshotSource{backup: profile.backup, repository: profile.Repository,
			name: profile.Panel, database: profile.Database, admissionArchiveDatabase: profile.AdmissionArchiveDatabase}, nil
	}
	if s.Source == "clickhouse" {
		profile, err := loadClickHouseSnapshot(s.SourceProfile)
		if err != nil || !profile.validSource() {
			return scheduledSnapshotSource{}, errors.Join(errClickHouseProfile, err)
		}
		profile.BackupID = id
		return scheduledSnapshotSource{backup: profile.backup, repository: profile.Repository, name: profile.Name}, nil
	}
	if s.Source == "redis" || s.Source == "valkey" {
		profile, err := loadCacheSnapshot(s.SourceProfile)
		if err != nil || profile.Engine != s.Source || !profile.validSource() {
			return scheduledSnapshotSource{}, errors.Join(errCacheProfile, err)
		}
		profile.BackupID = id
		return scheduledSnapshotSource{backup: profile.backup, repository: profile.Repository, name: profile.Name}, nil
	}
	if s.Source == "website-files" {
		files, err := loadFilesBackup(s.SourceProfile)
		if err != nil {
			return scheduledSnapshotSource{}, err
		}
		files.BackupID = id
		return scheduledSnapshotSource{backup: files.backup, repository: files.Repository, name: files.Name}, nil
	}
	if s.Source == "postgresql" {
		db, err := loadSiteDatabase(s.SourceProfile)
		if err != nil {
			return scheduledSnapshotSource{}, err
		}
		db.profile.BackupID = id
		return scheduledSnapshotSource{backup: db.backupPostgresStream, repository: db.profile.BackupRoot, name: db.bundle.Application.Name}, nil
	}
	db, err := loadDatabaseTemplate(s.SourceProfile, "lnmp")
	if err != nil {
		return scheduledSnapshotSource{}, err
	}
	db.profile.BackupID = id
	return scheduledSnapshotSource{backup: db.backupMySQL, repository: db.profile.BackupRoot, name: db.bundle.Application.Name}, nil
}

type scheduledRemotePublication struct {
	receipt      SnapshotTransferReceipt
	verification RemoteVerification
}

func scheduledTransfer(ctx context.Context, transfer SnapshotTransfer, snapshot SnapshotManifest, verifyRemoteOnReplay bool) (_ scheduledRemotePublication, retErr error) {
	repo, err := openSnapshotRepository(ctx, transfer.Repository)
	if err != nil {
		return scheduledRemotePublication{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	dir := filepath.Join(transfer.Repository, transfer.BackupID)
	manifest, err := readPrivate(filepath.Join(dir, "manifest.json"), 64<<10)
	if err != nil {
		return scheduledRemotePublication{}, err
	}
	var current SnapshotManifest
	if decodeSiteJSON(manifest, &current) != nil || current != snapshot {
		return scheduledRemotePublication{}, errSnapshotTransfer
	}
	binding, err := json.Marshal(transfer)
	if err != nil {
		return scheduledRemotePublication{}, err
	}
	credentials, err := readPrivate(transfer.Config, 64<<10)
	if err != nil {
		return scheduledRemotePublication{}, err
	}
	if sum(credentials) != transfer.configSHA {
		return scheduledRemotePublication{}, errSnapshotTransfer
	}
	stamp := filepath.Join(dir, ".remote-"+sum(append(binding, credentials...)))
	digest := sum(manifest)
	var cached SnapshotTransferReceipt
	cacheOK := DecodeFile(stamp, &cached) == nil && cached.ID == transfer.BackupID && cached.ManifestSHA256 == digest &&
		cached.Backend == transfer.Backend && cached.Bytes == snapshot.Bytes && cached.ResumedBytes == 0
	if cacheOK {
		present, err := transfer.confirmScheduledPublication(ctx, digest, verifyRemoteOnReplay)
		if err != nil {
			return scheduledRemotePublication{}, err
		}
		if present {
			verification := RemoteManifestVerified
			if verifyRemoteOnReplay {
				verification = RemotePayloadVerified
			}
			return scheduledRemotePublication{receipt: cached, verification: verification}, nil
		}
	}
	receipt, err := transfer.uploadLocked(ctx)
	if err != nil {
		return scheduledRemotePublication{}, err
	}
	publication := scheduledRemotePublication{receipt: receipt, verification: RemotePayloadVerified}
	if cacheOK && receipt == cached {
		return publication, nil
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return scheduledRemotePublication{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return scheduledRemotePublication{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if err := publishSiteContent(root, filepath.Base(stamp), raw); err != nil {
		return scheduledRemotePublication{}, err
	}
	return publication, nil
}

func (t SnapshotTransfer) confirmScheduledPublication(ctx context.Context, digest string, verifyPayload bool) (bool, error) {
	objects, err := t.listRemoteObjects(ctx, t.RemoteRetention)
	if err != nil {
		return false, err
	}
	files := objects[remoteSnapshotKey{id: t.BackupID, checksum: digest}]
	if files.retirement {
		return false, errRemoteRetirementPending
	}
	if !files.manifest {
		return false, nil
	}
	_, meta, err := t.fetchManifest(ctx, digest)
	if err != nil {
		return false, err
	}
	if files.payload && verifyPayload {
		if err := t.verifyRemote(ctx, t.remotePath(digest, "payload"), meta); err != nil {
			return false, errors.Join(err, ctx.Err())
		}
	}
	return files.payload, nil
}
