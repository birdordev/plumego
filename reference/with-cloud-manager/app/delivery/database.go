package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const maxDatabaseBackup = 64 << 20

var (
	errDatabase        = errors.New("cannot verify site PostgreSQL state")
	containerIDPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type DatabaseProfile struct {
	Name         string `json:"name"`
	Version      string `json:"version"`
	Bundle       string `json:"bundle"`
	DockerBinary string `json:"docker_binary"`
	BackupRoot   string `json:"backup_root"`
	BackupID     string `json:"backup_id"`
}

type DatabaseSnapshot struct {
	ID        string    `json:"id"`
	Source    string    `json:"source"`
	Engine    string    `json:"engine"`
	Image     string    `json:"image"`
	Database  string    `json:"database"`
	CreatedAt time.Time `json:"created_at"`
	SQLSHA256 string    `json:"sql_sha256"`
	Bytes     int       `json:"bytes"`
}

type siteDatabase struct {
	profile DatabaseProfile
	bundle  ComposeBundle
}

func loadSiteDatabase(path string) (siteDatabase, error) {
	return loadDatabaseTemplate(path, "web-postgres")
}

func loadDatabaseTemplate(path, template string) (siteDatabase, error) {
	var p DatabaseProfile
	if err := DecodeFile(path, &p); err != nil {
		return siteDatabase{}, err
	}
	if !namePattern.MatchString(p.Name) || !versionPattern.MatchString(p.Version) ||
		!safeAbsolute(p.DockerBinary) || !namePattern.MatchString(p.BackupID) || privateDirectory(p.BackupRoot) != nil {
		return siteDatabase{}, errDatabase
	}
	b, err := ReadComposeBundle(p.Bundle)
	if err != nil || b.Application.Template != template || b.Application.Database == nil || p.Name != b.Application.Name {
		return siteDatabase{}, errDatabase
	}
	return siteDatabase{profile: p, bundle: b}, nil
}

func (db siteDatabase) docker(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, db.profile.DockerBinary, append([]string{"--host", "unix://" + db.bundle.Target.Socket}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	return cmd
}

func (db siteDatabase) container(ctx context.Context) (string, error) {
	if db.bundle.Application.Template == "lnmp" {
		return db.containerWithStore(ctx, "-mysql", "/var/lib/mysql")
	}
	return db.containerWithStore(ctx, "-database", "/var/lib/postgresql/data")
}

func (db siteDatabase) recoveryDatabaseOnly(ctx context.Context, id string) bool {
	running, err := db.docker(ctx, "ps", "--no-trunc", "--filter", "label=com.docker.compose.project="+db.profile.Name, "--format", "{{.ID}}").Output()
	return err == nil && strings.TrimSpace(string(running)) == id
}

func (db siteDatabase) containerWithStore(ctx context.Context, suffix, destination string) (string, error) {
	engine, err := db.docker(ctx, "info", "--format", "{{.ID}}").Output()
	if err != nil || strings.TrimSpace(string(engine)) != db.bundle.Target.EngineID {
		return "", errDatabase
	}
	app := db.bundle.Application
	ids, err := db.docker(ctx, "ps", "--no-trunc", "--filter", "label=com.docker.compose.project="+app.Name,
		"--filter", "label=com.docker.compose.service=database", "--format", "{{.ID}}").Output()
	id := strings.TrimSpace(string(ids))
	if err != nil || !containerIDPattern.MatchString(id) {
		return "", errDatabase
	}
	doc, err := db.docker(ctx, "inspect", "--type=container", id).Output()
	var state []struct {
		Config struct {
			Image  string
			Labels map[string]string
		}
		State  struct{ Running bool }
		Mounts []struct {
			Name, Destination string
			RW                bool
		}
	}
	if err != nil || len(doc) > 128<<10 || json.Unmarshal(doc, &state) != nil || len(state) != 1 ||
		!state[0].State.Running || state[0].Config.Image != app.Database.Image ||
		state[0].Config.Labels[appLabel] != app.Name || state[0].Config.Labels[ComposeApplicationVersionLabel] != app.Version {
		return "", errDatabase
	}
	for _, mount := range state[0].Mounts {
		if mount.Name == app.Name+suffix && mount.Destination == destination && mount.RW {
			return id, nil
		}
	}
	return "", errDatabase
}

func (db siteDatabase) dbCommand(ctx context.Context, id, binary string, interactive bool, args ...string) *exec.Cmd {
	prefix := []string{"exec", "--user", "postgres"}
	if interactive {
		prefix = append(prefix, "-i")
	}
	prefix = append(prefix, id, binary, "--no-password", "--username", db.bundle.Application.Database.User, "--dbname", db.bundle.Application.Database.Name)
	return db.docker(ctx, append(prefix, args...)...)
}

func readPostgresDump(ctx context.Context, cmd *exec.Cmd, limit int64) ([]byte, error) {
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.Join(errDatabase, err)
	}
	if err := cmd.Start(); err != nil {
		return nil, errors.Join(errDatabase, err, ctx.Err())
	}
	sql, readErr := io.ReadAll(io.LimitReader(pipe, limit+1))
	var stopErr error
	if readErr != nil || int64(len(sql)) > limit {
		stopErr = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if waitErr != nil || readErr != nil || len(sql) == 0 || int64(len(sql)) > limit {
		return nil, errors.Join(errors.New("snapshot failed or exceeded the backup size limit"), readErr, stopErr, waitErr, ctx.Err())
	}
	return sql, nil
}

func BackupDatabase(ctx context.Context, profile string) (DatabaseSnapshot, error) {
	db, err := loadSiteDatabase(profile)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	return db.backup(ctx)
}

func (db siteDatabase) backup(ctx context.Context) (_ DatabaseSnapshot, retErr error) {
	repo, err := openSnapshotRepository(ctx, db.profile.BackupRoot)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	limit, err := repo.reserve(ctx, db.profile.BackupID, "")
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	limit = min(limit, maxDatabaseBackup)
	base := filepath.Join(db.profile.BackupRoot, db.profile.BackupID)
	id, err := db.container(ctx)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	cmd := db.dbCommand(ctx, id, "pg_dump", false, "--no-owner", "--no-privileges", "--exclude-schema=cloud_manager_delivery")
	sql, err := readPostgresDump(ctx, cmd, limit)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	current, err := db.container(ctx)
	if err != nil || current != id {
		return DatabaseSnapshot{}, errDatabase
	}
	snapshot := DatabaseSnapshot{ID: db.profile.BackupID, Source: db.profile.Name, Engine: db.bundle.Target.EngineID,
		Image: db.bundle.Application.Database.Image, Database: db.bundle.Application.Database.Name, CreatedAt: time.Now().UTC(),
		SQLSHA256: sum(sql), Bytes: len(sql)}
	manifest, err := json.Marshal(snapshot)
	if err != nil {
		return DatabaseSnapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		return DatabaseSnapshot{}, err
	}
	if err := publishBundle(db.profile.BackupRoot, base, map[string][]byte{"bundle.json": manifest, "database.sql": sql}); err != nil {
		return DatabaseSnapshot{}, err
	}
	return snapshot, nil
}

func (db siteDatabase) readSnapshot() (DatabaseSnapshot, []byte, error) {
	dir := filepath.Join(db.profile.BackupRoot, db.profile.BackupID)
	var snapshot DatabaseSnapshot
	bad := DatabaseSnapshot{}
	if privateDirectory(dir) != nil || DecodeFile(filepath.Join(dir, "bundle.json"), &snapshot) != nil ||
		snapshot.ID != db.profile.BackupID || !namePattern.MatchString(snapshot.Source) || !identifier(snapshot.Engine) ||
		snapshot.Image != db.bundle.Application.Database.Image || !sqlNamePattern.MatchString(snapshot.Database) ||
		snapshot.CreatedAt.IsZero() || snapshot.Source == db.profile.Name && snapshot.Engine == db.bundle.Target.EngineID {
		return bad, nil, errors.New("snapshot requires a distinct compatible recovery target")
	}
	raw, err := readPrivate(filepath.Join(dir, "database.sql"), maxDatabaseBackup)
	if err != nil || len(raw) != snapshot.Bytes || len(raw) == 0 || sum(raw) != snapshot.SQLSHA256 {
		return bad, nil, errDatabase
	}
	return snapshot, raw, nil
}

type RestoreIntent struct {
	Name           string
	Version        string
	ArtifactSHA256 string
	BaselineSHA256 string
	SHA256         string
}

func (db siteDatabase) restoreIntent(snapshot DatabaseSnapshot, container string) RestoreIntent {
	meta, _ := json.Marshal(snapshot)
	bound := []string{db.profile.Name, db.profile.Version, db.bundle.SHA256, db.bundle.Target.EngineID, db.bundle.Target.Socket, db.profile.DockerBinary, sum(meta)}
	artifact, baseline := sum([]byte(strings.Join(bound, "\x00"))), sum([]byte(container))
	return RestoreIntent{Name: db.profile.Name, Version: db.profile.Version, ArtifactSHA256: artifact, BaselineSHA256: baseline,
		SHA256: sum([]byte("site-postgres-restore\x00" + artifact + "\x00" + baseline))}
}

const restoreCheck = `
DO $verify$
BEGIN
 IF EXISTS (SELECT 1 FROM pg_namespace WHERE nspname NOT IN ('pg_catalog','information_schema','public') AND nspname NOT LIKE 'pg_temp_%' AND nspname NOT LIKE 'pg_toast%')
 OR EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public')
 OR EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='public')
 OR EXISTS (SELECT 1 FROM pg_type t JOIN pg_namespace n ON n.oid=t.typnamespace WHERE n.nspname='public')
 OR EXISTS (SELECT 1 FROM pg_extension WHERE extname<>'plpgsql')
 THEN RAISE EXCEPTION 'recovery target is not empty'; END IF;
END $verify$;
`

func (db siteDatabase) psql(ctx context.Context, id string, args ...string) *exec.Cmd {
	return db.dbCommand(ctx, id, "psql", true, append([]string{"-X", "--quiet", "--set", "ON_ERROR_STOP=1"}, args...)...)
}

func PlanDatabaseRestore(ctx context.Context, profile string) (RestoreIntent, error) {
	db, err := loadSiteDatabase(profile)
	if err != nil {
		return RestoreIntent{}, err
	}
	snapshot, _, err := db.readSnapshot()
	if err != nil {
		return RestoreIntent{}, err
	}
	id, err := db.container(ctx)
	if err != nil || db.psql(ctx, id, "--command", restoreCheck).Run() != nil {
		return RestoreIntent{}, errors.New("restore requires an empty PostgreSQL recovery database")
	}
	return db.restoreIntent(snapshot, id), nil
}

func RestoreDatabase(ctx context.Context, profile string, approved RestoreIntent, execute bool, authorize func(context.Context) error) (bool, bool) {
	db, err := loadSiteDatabase(profile)
	if err != nil {
		return false, false
	}
	snapshot, sql, err := db.readSnapshot()
	if err != nil {
		return false, false
	}
	id, err := db.container(ctx)
	if err != nil || db.restoreIntent(snapshot, id) != approved {
		return false, false
	}
	ready, dispatched, err := db.applyPostgresRestore(ctx, id, bytes.NewReader(sql), approved.SHA256, execute, authorize)
	return ready && err == nil, dispatched
}
