package delivery

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
)

const (
	panelSnapshotEngine     = "cloud-manager-panel"
	panelDatabaseEntry      = "panel.dump"
	panelAdmissionEntry     = "admission-archive.dump"
	maxPanelSettingsFiles   = 32
	maxPanelSettingsBytes   = 1 << 20
	maxPanelServiceFileSize = 64 << 10
)

type PanelSnapshotProfile struct {
	Panel                    string            `json:"panel"`
	BackupID                 string            `json:"backup_id"`
	Repository               string            `json:"repository"`
	PostgresBin              string            `json:"postgres_bin"`
	ServiceFile              string            `json:"service_file"`
	Database                 string            `json:"database"`
	Settings                 map[string]string `json:"settings"`
	AdmissionArchiveDatabase string            `json:"admission_archive_database,omitempty"`
}

func loadPanelSnapshotProfile(profile string) (PanelSnapshotProfile, error) {
	var p PanelSnapshotProfile
	if err := DecodeFile(profile, &p); err != nil {
		return PanelSnapshotProfile{}, err
	}
	if !namePattern.MatchString(p.Panel) || !sqlNamePattern.MatchString(p.Database) || !safeAbsolute(p.PostgresBin) ||
		len(p.Settings) < 1 || len(p.Settings) > maxPanelSettingsFiles ||
		(p.AdmissionArchiveDatabase != "" && !sqlNamePattern.MatchString(p.AdmissionArchiveDatabase)) {
		return PanelSnapshotProfile{}, errors.New("invalid panel backup profile")
	}
	return p, nil
}

func BackupPanel(ctx context.Context, profile string) (SnapshotManifest, error) {
	p, err := loadPanelSnapshotProfile(profile)
	if err != nil {
		return SnapshotManifest{}, err
	}
	return p.backup(ctx)
}

func (p PanelSnapshotProfile) backup(ctx context.Context) (_ SnapshotManifest, retErr error) {
	if !namePattern.MatchString(p.BackupID) {
		return SnapshotManifest{}, errors.New("invalid panel backup ID")
	}
	repo, err := openSnapshotRepository(ctx, p.Repository)
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	service, err := readPrivate(p.ServiceFile, maxPanelServiceFileSize)
	if err != nil {
		return SnapshotManifest{}, err
	}
	settings := make(map[string][]byte, len(p.Settings))
	names := make([]string, 0, len(p.Settings))
	for name, path := range p.Settings {
		if !namePattern.MatchString(name) {
			return SnapshotManifest{}, errors.New("invalid panel setting name")
		}
		data, err := readPrivate(path, maxPanelSettingsBytes)
		if err != nil {
			return SnapshotManifest{}, fmt.Errorf("panel setting %s: %w", name, err)
		}
		settings[name] = data
		names = append(names, name)
	}
	slices.Sort(names)
	stage, err := os.MkdirTemp(repo.path, ".panel-connection-")
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	servicePath := filepath.Join(stage, "pg_service.conf")
	if err := writeBundleFile(servicePath, service); err != nil {
		return SnapshotManifest{}, err
	}
	meta := SnapshotManifest{ID: p.BackupID, Engine: panelSnapshotEngine, Source: p.Panel, Database: p.Database,
		AdmissionArchiveDatabase: p.AdmissionArchiveDatabase}
	return repo.writeSnapshot(ctx, meta, func(out io.Writer) error {
		return writePanelArchive(ctx, p, servicePath, names, settings, out)
	})
}

func writePanelArchive(ctx context.Context, p PanelSnapshotProfile, servicePath string, names []string, settings map[string][]byte, out io.Writer) (retErr error) {
	archive := zip.NewWriter(out)
	defer func() { retErr = errors.Join(retErr, archive.Close()) }()
	for _, name := range names {
		entry, err := archive.CreateHeader(&zip.FileHeader{Name: "settings/" + name, Method: zip.Store})
		if err != nil {
			return err
		}
		if _, err := entry.Write(settings[name]); err != nil {
			return err
		}
	}
	const panelProbe = "SELECT 'ready' WHERE to_regclass('public.cmp_instance_operations') IS NOT NULL AND to_regclass('public.cmp_local_workspace_catalogs') IS NOT NULL"
	if err := writePanelDatabase(ctx, archive, p.PostgresBin, servicePath, panelDatabaseEntry, "panel", p.Database, panelProbe); err != nil {
		return err
	}
	if p.AdmissionArchiveDatabase == "" {
		return nil
	}
	const archiveProbe = "SELECT 'ready' WHERE to_regclass('public.cmp_archived_admissions') IS NOT NULL AND to_regclass('public.cmp_archived_admission_confirmations') IS NOT NULL AND to_regclass('public.cmp_instance_operations') IS NULL"
	return writePanelDatabase(ctx, archive, p.PostgresBin, servicePath, panelAdmissionEntry, "admission-archive", p.AdmissionArchiveDatabase, archiveProbe)
}

func writePanelDatabase(ctx context.Context, archive *zip.Writer, binDir, servicePath, entry, service, database, query string) error {
	connection := "service=" + service + " dbname=" + database
	env := []string{"LANG=C", "PATH=/usr/bin:/bin", "PGSERVICEFILE=" + servicePath, "PGCONNECT_TIMEOUT=5",
		"PGSYSCONFDIR=" + filepath.Dir(servicePath), "HOME=" + filepath.Dir(servicePath)}
	probe := exec.CommandContext(ctx, filepath.Join(binDir, "psql"), "--dbname="+connection, "--no-password",
		"--no-psqlrc", "--tuples-only", "--no-align", "--set=ON_ERROR_STOP=1", "--command", query)
	probe.Env = env
	result, err := probe.Output()
	if err != nil || string(result) != "ready\n" {
		return errors.Join(fmt.Errorf("cannot verify source database for %s", entry), ctx.Err())
	}
	dump, err := archive.CreateHeader(&zip.FileHeader{Name: entry, Method: zip.Store})
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(binDir, "pg_dump"), "--dbname="+connection, "--no-password",
		"--format=custom", "--no-owner", "--no-privileges", "--no-tablespaces")
	cmd.Env, cmd.Stdout = env, dump
	if err := cmd.Run(); err != nil {
		return errors.Join(fmt.Errorf("cannot back up database for %s: %w", entry, err), ctx.Err())
	}
	return nil
}
