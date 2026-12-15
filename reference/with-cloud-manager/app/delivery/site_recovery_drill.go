package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

type SiteRecoveryDrillProfile struct {
	Name            string               `json:"name"`
	Version         string               `json:"version"`
	Repository      string               `json:"repository"`
	PointID         string               `json:"point_id"`
	PointSHA256     string               `json:"point_sha256"`
	DatabaseProfile string               `json:"database_profile"`
	Destination     string               `json:"destination"`
	FailureAt       time.Time            `json:"failure_at"`
	MaxRPOMillis    *int64               `json:"max_rpo_ms"`
	MaxRTOMillis    int64                `json:"max_rto_ms"`
	FileSample      string               `json:"file_sample"`
	FileSHA256      string               `json:"file_sha256"`
	DatabaseSample  SiteRowProbe         `json:"database_sample"`
	NativeMySQL     *NativeRecoveryMySQL `json:"native_mysql,omitempty"`
	ConsoleRecovery bool                 `json:"console_recovery,omitempty"`
	ProtectUntil    time.Time            `json:"protect_until,omitzero"`
}

const NativeRecoveryDrillMode = "native-lnmp"

type NativeRecoveryMySQL struct {
	Server NativeLNMPBinary `json:"mysqld"`
	Client NativeLNMPBinary `json:"mysql"`
}

type SiteRowProbe struct {
	Table     string `json:"table"`
	KeyColumn string `json:"key_column"`
	Key       *int64 `json:"key"`
	Column    string `json:"column"`
	SHA256    string `json:"sha256"`
}

type SiteRecoveryDrillSummary struct {
	PointID           string    `json:"point_id"`
	PointSHA256       string    `json:"point_sha256"`
	FailureAt         time.Time `json:"failure_at"`
	MaxRPOMS          int64     `json:"max_rpo_ms"`
	MaxRTOMS          int64     `json:"max_rto_ms"`
	Mode              string    `json:"mode,omitempty"`
	CatalogGeneration string    `json:"catalog_generation,omitempty"`
	ProtectUntil      time.Time `json:"protect_until,omitzero"`
}

type SiteRecoveryDrillPlan struct {
	RestoreIntent
	Summary SiteRecoveryDrillSummary
}

type siteRecoveryDrill struct {
	profile  SiteRecoveryDrillProfile
	point    SiteRecoveryPoint
	db       siteDatabase
	database RestoreIntent
	approval RestoreIntent
	id       string
}

var errRecoveryDrill = errors.New("cannot verify approved site recovery and readback")

func (p SiteRecoveryDrillProfile) valid(now time.Time) bool {
	sample := p.DatabaseSample
	databaseTarget := p.NativeMySQL == nil && safeAbsolute(p.DatabaseProfile) ||
		p.NativeMySQL != nil && p.DatabaseProfile == "" && validUnitPath(p.Destination)
	return namePattern.MatchString(p.Name) && versionPattern.MatchString(p.Version) &&
		namePattern.MatchString(p.PointID) && hexDigestPattern.MatchString(p.PointSHA256) &&
		databaseTarget && canonicalPrivateRecoveryDir(p.Repository) &&
		safeAbsolute(p.Destination) && namePattern.MatchString(filepath.Base(p.Destination)) &&
		canonicalPrivateRecoveryDir(filepath.Dir(p.Destination)) &&
		disjointSnapshotLocations(p.Destination, p.Repository) &&
		!p.FailureAt.IsZero() && !p.FailureAt.After(now) &&
		(p.ProtectUntil.IsZero() || validRecoveryProtectionDeadline(p.ProtectUntil)) &&
		p.MaxRPOMillis != nil && *p.MaxRPOMillis >= 0 && p.MaxRTOMillis > 0 &&
		p.FileSample != "." && fs.ValidPath(p.FileSample) && validSitePath(p.FileSample) &&
		hexDigestPattern.MatchString(p.FileSHA256) && sample.Key != nil &&
		sqlNamePattern.MatchString(sample.Table) && sample.Table != mysqlReceiptTable &&
		sqlNamePattern.MatchString(sample.KeyColumn) && sqlNamePattern.MatchString(sample.Column) &&
		hexDigestPattern.MatchString(sample.SHA256)
}

func canonicalPrivateRecoveryDir(path string) bool {
	actual, err := filepath.EvalSymlinks(path)
	return err == nil && actual == path && privateDirectory(path) == nil
}

type recoveryPointAccess uint8

const (
	activeRecoveryPoint recoveryPointAccess = iota
	verifyRecoveryPayloads
	readRecoveryHistory
)

func loadSiteRecoveryDrill(ctx context.Context, path string, access recoveryPointAccess) (siteRecoveryDrill, error) {
	var drill siteRecoveryDrill
	if err := DecodeFile(path, &drill.profile); err != nil {
		return drill, err
	}
	p := &drill.profile
	p.FailureAt = p.FailureAt.UTC()
	if !p.valid(time.Now()) {
		return drill, restorePhase("profile", errRecoveryDrill)
	}
	p.ProtectUntil = p.ProtectUntil.UTC()
	if access != readRecoveryHistory && !p.recoverySummary().ProtectionCurrent(time.Now()) {
		return drill, restorePhase("recovery_protection", ErrRecoveryProtectionExpired)
	}
	receipt, err := loadDrillRecoveryPoint(ctx, *p, access)
	if err != nil || p.FailureAt.Before(receipt.Point.WindowEnd) {
		return drill, restorePhase("recovery_point", errors.Join(errRecoveryDrill, err))
	}
	drill.point = receipt.Point
	if p.NativeMySQL != nil || drill.point.NativeLNMP != nil {
		if err := drill.bindNative(ctx, access == verifyRecoveryPayloads); err != nil {
			return drill, err
		}
		return drill, nil
	}
	drill.db, err = loadDatabaseTemplate(p.DatabaseProfile, drill.point.Application.Template)
	if err != nil {
		return drill, err
	}
	db := drill.db
	target, meta := db.bundle.Application, drill.point.Database.Manifest
	if db.profile.Name != p.Name || db.profile.Version != p.Version ||
		db.profile.BackupRoot != p.Repository || db.profile.BackupID != meta.ID ||
		target.Database.Image != meta.Image || target.Database.Name != meta.Database ||
		target.Name == meta.Source && db.bundle.Target.EngineID == meta.EngineID ||
		!disjointSnapshotLocations(p.Destination, filepath.Dir(db.profile.Bundle)) ||
		!disjointSnapshotLocations(p.Destination, p.DatabaseProfile) {
		return drill, errRecoveryDrill
	}
	drill.id, err = db.container(ctx)
	if err != nil || !db.recoveryDatabaseOnly(ctx, drill.id) || !db.isolatedRecoveryNetwork(ctx, drill.id) {
		return drill, errRecoveryDrill
	}
	if meta.Engine == "mysql" {
		drill.database, err = db.mysqlRestoreIntent(meta, drill.id)
	} else {
		drill.database, err = db.postgresStreamIntent(meta, drill.id)
	}
	if err != nil {
		return drill, err
	}
	private := *p
	private.ConsoleRecovery = false
	bound, err := json.Marshal(struct {
		Profile  SiteRecoveryDrillProfile
		Database RestoreIntent
	}{private, drill.database})
	if err != nil {
		return drill, err
	}
	artifact, baseline := sum(bound), drill.database.BaselineSHA256
	drill.approval = RestoreIntent{Name: p.Name, Version: p.Version, ArtifactSHA256: artifact,
		BaselineSHA256: baseline, SHA256: sum([]byte("site-recovery-drill\x00" + artifact + "\x00" + baseline))}
	return drill, nil
}

func loadDrillRecoveryPoint(ctx context.Context, p SiteRecoveryDrillProfile, access recoveryPointAccess) (_ SiteRecoveryReceipt, retErr error) {
	repo, err := openRecoveryRepository(ctx, p.Repository)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	if access == verifyRecoveryPayloads {
		return repo.verifyRecoveryPoint(ctx, p.PointID, p.PointSHA256)
	}
	return repo.lookupRecoveryPointRecord(p.PointID, p.PointSHA256, access == readRecoveryHistory)
}

func (p SiteRecoveryDrillProfile) recoverySummary() SiteRecoveryDrillSummary {
	var mode string
	if p.NativeMySQL != nil {
		mode = NativeRecoveryDrillMode
	}
	return SiteRecoveryDrillSummary{
		PointID: p.PointID, PointSHA256: p.PointSHA256, FailureAt: p.FailureAt, MaxRPOMS: *p.MaxRPOMillis, MaxRTOMS: p.MaxRTOMillis, Mode: mode,
		ProtectUntil: p.ProtectUntil,
	}
}

func (d siteRecoveryDrill) plan() SiteRecoveryDrillPlan {
	return SiteRecoveryDrillPlan{RestoreIntent: d.approval, Summary: d.profile.recoverySummary()}
}

func PlanSiteRecoveryDrill(ctx context.Context, profile string) (SiteRecoveryDrillPlan, error) {
	drill, err := loadSiteRecoveryDrill(ctx, profile, verifyRecoveryPayloads)
	if err != nil {
		return SiteRecoveryDrillPlan{}, err
	}
	if _, err := os.Lstat(drill.profile.Destination); !errors.Is(err, os.ErrNotExist) || !drill.databaseEmpty(ctx) {
		return SiteRecoveryDrillPlan{}, errRecoveryDrill
	}
	if drill.profile.ConsoleRecovery {
		return drill.consolePlan()
	}
	return drill.plan(), nil
}

func (d siteRecoveryDrill) databaseEmpty(ctx context.Context) bool {
	if d.profile.NativeMySQL != nil {
		return true // 原生恢复仅在新暂存目录中初始化实例。
	}
	if d.point.Database.Manifest.Engine == "mysql" {
		return d.db.mysqlRestoreEligible(ctx, d.id) == nil
	}
	return d.db.psql(ctx, d.id, "--command", restoreCheck).Run() == nil
}
