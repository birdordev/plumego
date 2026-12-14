package delivery

import (
	"archive/zip"
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type PanelRestoreStage struct {
	BackupID                 string   `json:"backup_id"`
	ManifestSHA256           string   `json:"manifest_sha256"`
	Database                 string   `json:"database"`
	Settings                 []string `json:"settings"`
	AdmissionArchiveDatabase string   `json:"admission_archive_database,omitempty"`
}

func StagePanelRestore(ctx context.Context, repository, id, digest, destination string) (_ PanelRestoreStage, retErr error) {
	if !hexDigestPattern.MatchString(digest) || !safeAbsolute(destination) ||
		privateDirectory(filepath.Dir(destination)) != nil {
		return PanelRestoreStage{}, errors.New("panel restore requires a verified digest and a new private destination")
	}
	realRepository, repoErr := filepath.EvalSymlinks(repository)
	parent, parentErr := filepath.EvalSymlinks(filepath.Dir(destination))
	if err := errors.Join(repoErr, parentErr); err != nil {
		return PanelRestoreStage{}, err
	}
	if !disjointSnapshotLocations(realRepository, filepath.Join(parent, filepath.Base(destination))) {
		return PanelRestoreStage{}, errors.New("panel restore destination overlaps the snapshot repository")
	}
	repo, err := openSnapshotRepository(ctx, repository)
	if err != nil {
		return PanelRestoreStage{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return PanelRestoreStage{}, errors.Join(errors.New("panel restore destination must be new"), err)
	}
	meta, file, err := openSnapshot(repository, id)
	if err != nil {
		return PanelRestoreStage{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	manifest, err := readPrivate(filepath.Join(repository, id, "manifest.json"), 64<<10)
	if err != nil {
		return PanelRestoreStage{}, err
	}
	var approved SnapshotManifest
	if subtle.ConstantTimeCompare([]byte(sum(manifest)), []byte(digest)) != 1 ||
		decodeSiteJSON(manifest, &approved) != nil || approved != meta || meta.Engine != panelSnapshotEngine ||
		!namePattern.MatchString(meta.Source) || !sqlNamePattern.MatchString(meta.Database) ||
		(meta.AdmissionArchiveDatabase != "" && !sqlNamePattern.MatchString(meta.AdmissionArchiveDatabase)) {
		return PanelRestoreStage{}, errors.New("panel snapshot manifest does not match approval")
	}
	if err := verifySnapshot(ctx, file, meta); err != nil {
		return PanelRestoreStage{}, err
	}
	archive, err := zip.NewReader(file, meta.Bytes)
	if err != nil {
		return PanelRestoreStage{}, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".panel-restore-")
	if err != nil {
		return PanelRestoreStage{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	settingsDir := filepath.Join(stage, "settings")
	if err := os.Mkdir(settingsDir, 0700); err != nil {
		return PanelRestoreStage{}, err
	}
	settings, err := extractPanelArchive(ctx, archive, stage, meta.AdmissionArchiveDatabase != "")
	if err != nil {
		return PanelRestoreStage{}, err
	}
	if err := syncDeliveryDirectory(settingsDir); err != nil {
		return PanelRestoreStage{}, err
	}
	if err := ctx.Err(); err != nil {
		return PanelRestoreStage{}, err
	}
	if err := publishSnapshotDirectory(stage, destination); err != nil {
		return PanelRestoreStage{}, err
	}
	return PanelRestoreStage{BackupID: id, ManifestSHA256: digest, Database: meta.Database, Settings: settings,
		AdmissionArchiveDatabase: meta.AdmissionArchiveDatabase}, nil
}

func extractPanelArchive(ctx context.Context, archive *zip.Reader, stage string, expectAdmissions bool) ([]string, error) {
	if len(archive.File) < 2 || len(archive.File) > maxPanelSettingsFiles+2 {
		return nil, errors.New("invalid panel archive entry count")
	}
	settings := make([]string, 0, len(archive.File)-1)
	foundDatabase, foundAdmissions := false, false
	for _, entry := range archive.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch {
		case entry.Name == panelDatabaseEntry || expectAdmissions && entry.Name == panelAdmissionEntry:
			if entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > uint64(maxSnapshotBytes) {
				return nil, errors.New("invalid panel database archive size")
			}
			foundDatabase = foundDatabase || entry.Name == panelDatabaseEntry
			foundAdmissions = foundAdmissions || entry.Name == panelAdmissionEntry
		case strings.HasPrefix(entry.Name, "settings/") &&
			namePattern.MatchString(strings.TrimPrefix(entry.Name, "settings/")) && entry.UncompressedSize64 <= maxPanelSettingsBytes:
			settings = append(settings, strings.TrimPrefix(entry.Name, "settings/"))
		default:
			return nil, errors.New("invalid panel archive entry")
		}
		if entry.Method != zip.Store || !entry.Mode().IsRegular() {
			return nil, errors.New("invalid panel archive entry type")
		}
		if err := extractPanelEntry(ctx, entry, stage); err != nil {
			return nil, err
		}
	}
	if !foundDatabase || foundAdmissions != expectAdmissions || len(settings) == 0 || len(settings) > maxPanelSettingsFiles {
		return nil, errors.New("incomplete panel archive")
	}
	return settings, nil
}

func extractPanelEntry(ctx context.Context, entry *zip.File, stage string) (retErr error) {
	body, err := entry.Open()
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, body.Close()) }()
	file, err := os.OpenFile(filepath.Join(stage, entry.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	stream := &snapshotWriter{ctx: ctx, dst: file}
	written, err := io.Copy(stream, io.LimitReader(body, int64(entry.UncompressedSize64)+1))
	if err != nil {
		return err
	}
	if written != int64(entry.UncompressedSize64) {
		return errors.New("panel archive entry size mismatch")
	}
	return file.Sync()
}
