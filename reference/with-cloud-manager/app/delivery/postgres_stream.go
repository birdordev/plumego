package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
)

func BackupPostgresStream(ctx context.Context, profile string) (SnapshotManifest, error) {
	db, err := loadSiteDatabase(profile)
	if err != nil {
		return SnapshotManifest{}, err
	}
	return db.backupPostgresStream(ctx)
}

func (db siteDatabase) backupPostgresStream(ctx context.Context) (SnapshotManifest, error) {
	id, err := db.container(ctx)
	if err != nil {
		return SnapshotManifest{}, err
	}
	app := db.bundle.Application
	meta := SnapshotManifest{ID: db.profile.BackupID, Engine: "postgresql", EngineID: db.bundle.Target.EngineID,
		Source: app.Name, Image: app.Database.Image, Database: app.Database.Name}
	return writeSnapshot(ctx, db.profile.BackupRoot, meta, func(out io.Writer) error {
		cmd := db.dbCommand(ctx, id, "pg_dump", false, "--no-owner", "--no-privileges", "--exclude-schema=cloud_manager_delivery")
		cmd.Stdout = out
		if err := cmd.Run(); err != nil {
			return errors.New("PostgreSQL streaming backup failed")
		}
		current, err := db.container(ctx)
		if err != nil || current != id {
			return errors.New("PostgreSQL container changed during backup")
		}
		return nil
	})
}

func (db siteDatabase) postgresStreamInput(ctx context.Context) (RestoreIntent, *os.File, string, error) {
	meta, file, err := openSnapshot(db.profile.BackupRoot, db.profile.BackupID)
	if err != nil {
		return RestoreIntent{}, nil, "", err
	}
	app := db.bundle.Application
	if meta.Engine != "postgresql" || meta.Image != app.Database.Image || !sqlNamePattern.MatchString(meta.Database) ||
		!namePattern.MatchString(meta.Source) || !identifier(meta.EngineID) ||
		(meta.Source == app.Name && meta.EngineID == db.bundle.Target.EngineID) || verifySnapshot(ctx, file, meta) != nil {
		_ = file.Close()
		return RestoreIntent{}, nil, "", errDatabase
	}
	id, err := db.container(ctx)
	if err != nil {
		_ = file.Close()
		return RestoreIntent{}, nil, "", err
	}
	intent, err := db.postgresStreamIntent(meta, id)
	if err != nil {
		_ = file.Close()
		return RestoreIntent{}, nil, "", err
	}
	return intent, file, id, nil
}

func (db siteDatabase) postgresStreamIntent(meta SnapshotManifest, id string) (RestoreIntent, error) {
	doc, err := json.Marshal(struct {
		Profile  DatabaseProfile
		Target   ComposeTarget
		Digest   string
		Manifest SnapshotManifest
	}{db.profile, db.bundle.Target, db.bundle.SHA256, meta})
	if err != nil {
		return RestoreIntent{}, err
	}
	artifact, baseline := sum(doc), sum([]byte(id))
	return RestoreIntent{Name: db.profile.Name, Version: db.profile.Version, ArtifactSHA256: artifact, BaselineSHA256: baseline,
		SHA256: sum([]byte("site-postgres-stream-restore\x00" + artifact + "\x00" + baseline))}, nil
}

func PlanPostgresStreamRestore(ctx context.Context, profile string) (RestoreIntent, error) {
	db, err := loadSiteDatabase(profile)
	if err != nil {
		return RestoreIntent{}, err
	}
	plan, file, id, err := db.postgresStreamInput(ctx)
	if err != nil {
		return RestoreIntent{}, err
	}
	defer func() { _ = file.Close() }()
	if db.psql(ctx, id, "--command", restoreCheck).Run() != nil {
		return RestoreIntent{}, errors.New("restore requires an empty PostgreSQL recovery database")
	}
	return plan, nil
}

func RestorePostgresStream(ctx context.Context, profile string, approved RestoreIntent, execute bool, authorize func(context.Context) error) (bool, bool) {
	db, err := loadSiteDatabase(profile)
	if err != nil {
		return false, false
	}
	plan, file, id, err := db.postgresStreamInput(ctx)
	if err != nil {
		return false, false
	}
	defer func() { _ = file.Close() }()
	if plan != approved {
		return false, false
	}
	return db.applyPostgresRestore(ctx, id, file, approved, execute, authorize)
}

func (db siteDatabase) applyPostgresRestore(ctx context.Context, id string, sql io.Reader, approved RestoreIntent, execute bool, authorize func(context.Context) error) (bool, bool) {
	observe := func() bool {
		result, err := db.psql(ctx, id, "--no-align", "--tuples-only", "--command", "SELECT approval_sha256 FROM cloud_manager_delivery.restore_receipt").Output()
		return err == nil && strings.TrimSpace(string(result)) == approved.SHA256
	}
	if observe() {
		return true, false
	}
	if !execute || db.psql(ctx, id, "--command", restoreCheck).Run() != nil || authorize == nil || authorize(ctx) != nil {
		return false, false
	}
	cmd := db.psql(ctx, id, "--single-transaction", "--file", "-")
	before := "SELECT pg_advisory_xact_lock(5270131624654381030);\n" + restoreCheck
	after := "\nCREATE SCHEMA cloud_manager_delivery;\nCREATE TABLE cloud_manager_delivery.restore_receipt (approval_sha256 text PRIMARY KEY);\n" +
		"INSERT INTO cloud_manager_delivery.restore_receipt VALUES ('" + approved.SHA256 + "');\n"
	cmd.Stdin = io.MultiReader(strings.NewReader(before), sql, strings.NewReader(after))
	if err := cmd.Run(); err != nil && ctx.Err() != nil {
		return false, true
	}
	return observe(), true
}
