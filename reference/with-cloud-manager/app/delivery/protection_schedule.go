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
	Name            string `json:"name"`
	Timezone        string `json:"timezone"`
	At              string `json:"at"`
	Missed          string `json:"missed"`
	Source          string `json:"source"`
	SourceProfile   string `json:"source_profile"`
	TransferProfile string `json:"transfer_profile,omitempty"`
}

type ProtectionTick struct {
	State    string                   `json:"state"`
	Slot     *time.Time               `json:"slot,omitempty"`
	Snapshot *SnapshotManifest        `json:"snapshot,omitempty"`
	Remote   *SnapshotTransferReceipt `json:"remote,omitempty"`
}

func (s ProtectionSchedule) latestSlot(now time.Time) (time.Time, error) {
	if !namePattern.MatchString(s.Name) || len(s.Name) > 45 || len(s.Timezone) > 80 || s.Timezone == "Local" ||
		(s.Missed != "latest" && s.Missed != "skip") || !safeAbsolute(s.SourceProfile) ||
		(s.TransferProfile != "" && !safeAbsolute(s.TransferProfile)) {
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
	switch spec.Source {
	case "website-files", "mysql", "postgresql", "redis", "valkey", "clickhouse":
	default:
		return ProtectionTick{}, errors.New("unsupported scheduled backup source")
	}
	slot, err := spec.latestSlot(now)
	if err != nil {
		return ProtectionTick{}, err
	}
	if slot.IsZero() {
		return ProtectionTick{State: "not_due"}, nil
	}
	id := spec.Name + "-" + slot.Format("20060102")
	create, root, source, err := spec.snapshotSource(id)
	if err != nil {
		return ProtectionTick{}, err
	}
	tick := ProtectionTick{Slot: &slot}
	if _, err := os.Lstat(filepath.Join(root, id)); errors.Is(err, os.ErrNotExist) {
		snapshot, err := create(ctx)
		if err != nil && !errors.Is(err, errSnapshotExists) {
			return tick, err
		}
		if err == nil {
			tick.Snapshot = &snapshot
			tick.State = "created"
		}
	}
	if tick.Snapshot == nil {
		meta, file, err := openSnapshot(root, id)
		if err != nil {
			return tick, err
		}
		defer func() { _ = file.Close() }()
		if meta.Engine != spec.Source || meta.Source != source || verifySnapshot(ctx, file, meta) != nil {
			return tick, errors.New("existing scheduled snapshot failed verification")
		}
		tick.Snapshot = &meta
		tick.State = "reused"
	}
	if spec.TransferProfile != "" {
		transfer, err := loadTransfer(ctx, spec.TransferProfile)
		if err != nil || transfer.Repository != root {
			return tick, errors.New("scheduled transfer repository differs from the backup repository")
		}
		transfer.BackupID = id
		receipt, err := scheduledTransfer(ctx, transfer)
		if err != nil {
			return tick, err
		}
		tick.Remote = &receipt
	}
	return tick, nil
}

func (s ProtectionSchedule) snapshotSource(id string) (func(context.Context) (SnapshotManifest, error), string, string, error) {
	if s.Source == "clickhouse" {
		profile, err := loadClickHouseSnapshot(s.SourceProfile)
		if err != nil || !profile.validSource() {
			return nil, "", "", errClickHouseProfile
		}
		profile.BackupID = id
		return profile.backup, profile.Repository, profile.Name, nil
	}
	if s.Source == "redis" || s.Source == "valkey" {
		profile, err := loadCacheSnapshot(s.SourceProfile)
		if err != nil || profile.Engine != s.Source || !profile.validSource() {
			return nil, "", "", errCacheProfile
		}
		profile.BackupID = id
		return profile.backup, profile.Repository, profile.Name, nil
	}
	if s.Source == "website-files" {
		files, err := loadFilesBackup(s.SourceProfile)
		if err != nil {
			return nil, "", "", err
		}
		files.BackupID = id
		return files.backup, files.Repository, files.Name, nil
	}
	if s.Source == "postgresql" {
		db, err := loadSiteDatabase(s.SourceProfile)
		if err != nil {
			return nil, "", "", err
		}
		db.profile.BackupID = id
		return db.backupPostgresStream, db.profile.BackupRoot, db.bundle.Application.Name, nil
	}
	db, err := loadDatabaseTemplate(s.SourceProfile, "lnmp")
	if err != nil {
		return nil, "", "", err
	}
	db.profile.BackupID = id
	return db.backupMySQL, db.profile.BackupRoot, db.bundle.Application.Name, nil
}

func scheduledTransfer(ctx context.Context, transfer SnapshotTransfer) (SnapshotTransferReceipt, error) {
	repo, err := openSnapshotRepository(ctx, transfer.Repository)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	defer repo.close()
	dir := filepath.Join(transfer.Repository, transfer.BackupID)
	manifest, err := readPrivate(filepath.Join(dir, "manifest.json"), 64<<10)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	binding, err := json.Marshal(transfer)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	credentials, err := readPrivate(transfer.Config, 64<<10)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	stamp := filepath.Join(dir, ".remote-"+sum(append(binding, credentials...)))
	var receipt SnapshotTransferReceipt
	if err := DecodeFile(stamp, &receipt); err == nil && receipt.ID == transfer.BackupID &&
		receipt.ManifestSHA256 == sum(manifest) && receipt.Backend == transfer.Backend && receipt.Bytes > 0 {
		return receipt, nil
	}
	receipt, err = transfer.uploadLocked(ctx)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	defer func() { _ = root.Close() }()
	if err := publishSiteContent(root, filepath.Base(stamp), raw); err != nil {
		return SnapshotTransferReceipt{}, err
	}
	return receipt, nil
}
