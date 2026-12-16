package delivery

import (
	"context"
	"errors"
	"time"
)

type SiteRecoveryProfile struct {
	ID             string    `json:"id"`
	Repository     string    `json:"repository"`
	Bundle         string    `json:"bundle"`
	FilesBackup    string    `json:"files_backup_id"`
	DatabaseBackup string    `json:"database_backup_id"`
	WindowStart    time.Time `json:"window_start"`
	WindowEnd      time.Time `json:"window_end"`
}

type SiteRecoveryPoint struct {
	Version       int                       `json:"format_version"`
	ID            string                    `json:"id"`
	Application   Application               `json:"application,omitzero"`
	SourcePort    int                       `json:"source_loopback_port"`
	ComposeSHA256 string                    `json:"compose_sha256,omitempty"`
	WindowStart   time.Time                 `json:"window_start"`
	WindowEnd     time.Time                 `json:"window_end"`
	Files         RecoveryArtifact          `json:"files"`
	Database      RecoveryArtifact          `json:"database"`
	NativeLNMP    *NativeLNMPRecoverySource `json:"native_lnmp,omitempty"`
}

type RecoveryArtifact struct {
	Manifest       SnapshotManifest `json:"manifest"`
	ManifestSHA256 string           `json:"manifest_sha256"`
}

type SiteRecoveryReceipt struct {
	Point  SiteRecoveryPoint `json:"point"`
	SHA256 string            `json:"sha256"`
}

var errSiteRecoveryPoint = errors.New("cannot verify the site recovery point or its snapshots")

func RecordSiteRecoveryPoint(ctx context.Context, profile string) (_ SiteRecoveryReceipt, retErr error) {
	var input SiteRecoveryProfile
	if err := DecodeFile(profile, &input); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if !namePattern.MatchString(input.ID) || !namePattern.MatchString(input.FilesBackup) ||
		!namePattern.MatchString(input.DatabaseBackup) || input.FilesBackup == input.DatabaseBackup ||
		input.WindowEnd.After(time.Now()) {
		return SiteRecoveryReceipt{}, errSiteRecoveryPoint
	}
	bundle, err := ReadComposeBundle(input.Bundle)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if recoveryDatabaseEngine(bundle.Application.Template) == "" {
		return SiteRecoveryReceipt{}, errSiteRecoveryPoint
	}
	repo, err := openRecoveryRepository(ctx, input.Repository)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	files, err := repo.verifiedRecoveryArtifact(ctx, input.FilesBackup)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	database, err := repo.verifiedRecoveryArtifact(ctx, input.DatabaseBackup)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	point := SiteRecoveryPoint{Version: 1, ID: input.ID, Application: bundle.Application,
		SourcePort: bundle.Target.Port, ComposeSHA256: bundle.SHA256, WindowStart: input.WindowStart.UTC(),
		WindowEnd: input.WindowEnd.UTC(), Files: files, Database: database}
	if database.Manifest.EngineID != bundle.Target.EngineID || !point.valid() {
		return SiteRecoveryReceipt{}, errSiteRecoveryPoint
	}
	return repo.recordRecoveryPoint(ctx, point)
}

func recoveryDatabaseEngine(template string) string {
	switch template {
	case "lnmp":
		return "mysql"
	case "web-postgres":
		return "postgresql"
	default:
		return ""
	}
}

func (point SiteRecoveryPoint) valid() bool {
	if !namePattern.MatchString(point.ID) || point.SourcePort < 1 || point.SourcePort > 65535 ||
		point.WindowStart.IsZero() || point.WindowEnd.IsZero() || point.WindowStart.After(point.WindowEnd) {
		return false
	}
	if point.Version == 2 {
		return point.validNativeLNMP()
	}
	if point.Version != 1 || point.NativeLNMP != nil || point.Application.Validate() != nil || point.Application.Database == nil {
		return false
	}
	files, database := point.Files.Manifest, point.Database.Manifest
	engine := recoveryDatabaseEngine(point.Application.Template)
	if files.Engine != "website-files" || files.ID == database.ID || engine == "" || database.Engine != engine ||
		!identifier(database.EngineID) || database.Image != point.Application.Database.Image ||
		database.Database != point.Application.Database.Name {
		return false
	}
	if !point.validRecoveryArtifact(point.Files, point.Application.Name) || !point.validRecoveryArtifact(point.Database, point.Application.Name) {
		return false
	}
	compose, err := composeSpec(point.Application, ComposeTarget{Port: point.SourcePort})
	return err == nil && sum(compose) == point.ComposeSHA256
}

func (point SiteRecoveryPoint) validRecoveryArtifact(artifact RecoveryArtifact, source string) bool {
	meta := artifact.Manifest
	return selfContainedSnapshot(meta) && meta.Source == source && namePattern.MatchString(meta.ID) &&
		hexDigestPattern.MatchString(meta.SHA256) && hexDigestPattern.MatchString(artifact.ManifestSHA256) &&
		meta.Bytes > 0 && meta.Bytes <= maxSnapshotBytes && !meta.CreatedAt.Before(point.WindowStart) && !meta.CreatedAt.After(point.WindowEnd)
}

func (point SiteRecoveryPoint) artifacts() []RecoveryArtifact {
	if point.NativeLNMP != nil {
		return []RecoveryArtifact{point.Files, point.Database, point.NativeLNMP.Configuration}
	}
	return []RecoveryArtifact{point.Files, point.Database}
}
