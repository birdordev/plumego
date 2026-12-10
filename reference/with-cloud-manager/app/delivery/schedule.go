package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type BackupSchedule struct {
	Name            string `json:"name"`
	DatabaseProfile string `json:"database_profile"`
	IntervalMinutes int    `json:"interval_minutes"`
}

type BackupScheduleResult struct {
	Slot     time.Time        `json:"slot"`
	Reused   bool             `json:"reused"`
	Snapshot DatabaseSnapshot `json:"snapshot"`
}

// RunBackupSchedule executes or reconciles the current interval. A supervised
// host timer invokes it periodically so scheduling survives a console restart.
func RunBackupSchedule(ctx context.Context, path string, now time.Time) (BackupScheduleResult, error) {
	var schedule BackupSchedule
	if err := DecodeFile(path, &schedule); err != nil {
		return BackupScheduleResult{}, err
	}
	if !namePattern.MatchString(schedule.Name) || len(schedule.Name) > 40 || schedule.IntervalMinutes < 5 ||
		schedule.IntervalMinutes > 10080 || now.IsZero() {
		return BackupScheduleResult{}, errors.New("invalid site backup schedule")
	}
	db, err := loadSiteDatabase(schedule.DatabaseProfile)
	if err != nil {
		return BackupScheduleResult{}, err
	}
	result := BackupScheduleResult{Slot: now.UTC().Truncate(time.Duration(schedule.IntervalMinutes) * time.Minute)}
	db.profile.BackupID = schedule.Name + "-" + result.Slot.Format("20060102t1504")
	dir := filepath.Join(db.profile.BackupRoot, db.profile.BackupID)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if value, err := db.backup(ctx); err == nil {
			result.Snapshot = value
			return result, nil
		} else if _, observed := os.Lstat(dir); observed != nil {
			return BackupScheduleResult{}, err
		}
	}
	result.Snapshot, err = db.checkScheduledSnapshot(dir)
	if err != nil {
		return BackupScheduleResult{}, err
	}
	result.Reused = true
	return result, nil
}

func (db siteDatabase) checkScheduledSnapshot(path string) (DatabaseSnapshot, error) {
	var snap DatabaseSnapshot
	app := db.bundle.Application
	if privateDirectory(path) != nil || DecodeFile(filepath.Join(path, "bundle.json"), &snap) != nil ||
		snap.ID != db.profile.BackupID || snap.Source != app.Name || snap.Engine != db.bundle.Target.EngineID ||
		snap.Image != app.Database.Image || snap.Database != app.Database.Name || snap.CreatedAt.IsZero() {
		return DatabaseSnapshot{}, errors.New("backup schedule found an unverified snapshot")
	}
	sql, err := readPrivate(filepath.Join(path, "database.sql"), maxDatabaseBackup)
	if err != nil || len(sql) == 0 || len(sql) != snap.Bytes || sum(sql) != snap.SQLSHA256 {
		return DatabaseSnapshot{}, errors.New("backup schedule found a corrupt snapshot")
	}
	return snap, nil
}
