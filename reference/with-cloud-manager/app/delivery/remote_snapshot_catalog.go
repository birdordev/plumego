package delivery

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxRemoteSnapshotCandidates = 256
const maxRemoteSnapshotListing = 384 << 10

var errRemoteSnapshotCatalogLimit = errors.New("remote snapshot catalog exceeds the listing limit; select a backup ID or a narrower prefix")

type RemoteSnapshotEntry struct {
	ID                       string     `json:"id"`
	ManifestSHA256           string     `json:"manifest_sha256"`
	Status                   string     `json:"status"`
	Bytes                    int64      `json:"bytes,omitempty"`
	Engine                   string     `json:"engine,omitempty"`
	CreatedAt                *time.Time `json:"created_at,omitempty"`
	AdmissionArchiveDatabase string     `json:"admission_archive_database,omitempty"`
}

type RemoteSnapshotCatalog struct {
	Backend string                `json:"backend"`
	Entries []RemoteSnapshotEntry `json:"entries"`
}

type remoteSnapshotKey struct {
	id, checksum string
}

type remoteSnapshotObjects struct {
	manifest, payload, retirement bool
}

// ListRemoteSnapshots discovers published manifests under the configured encrypted prefix.
func ListRemoteSnapshots(ctx context.Context, profile string) (RemoteSnapshotCatalog, error) {
	t, err := loadSnapshotTransfer(ctx, profile, false, false)
	if err != nil {
		return RemoteSnapshotCatalog{}, err
	}
	return t.listRemoteSnapshots(ctx)
}

func (t SnapshotTransfer) listRemoteObjects(ctx context.Context, includeRetirement bool) (map[remoteSnapshotKey]remoteSnapshotObjects, error) {
	depth, pattern := 3, "/*/*/"
	if t.BackupID != "" {
		depth, pattern = 2, "/*/"
	}
	args := []string{"lsf", "--recursive", "--files-only", "--csv", "--format", "p",
		"--max-depth", strconv.Itoa(depth), "--include", pattern + "manifest.json", "--include", pattern + "payload"}
	if includeRetirement {
		args = append(args, "--include", pattern+remoteRetirementFile)
	}
	data, err := t.readOutput(ctx, maxRemoteSnapshotListing, true,
		append(args, t.Remote+":"+path.Join(t.Prefix, t.BackupID))...)
	if errors.Is(err, errSnapshotOutputLimit) {
		return nil, errRemoteSnapshotCatalogLimit
	}
	if err != nil {
		return nil, err
	}
	return readRemoteSnapshotListing(data, t.BackupID)
}

func (t SnapshotTransfer) listRemoteSnapshots(ctx context.Context) (RemoteSnapshotCatalog, error) {
	objects, err := t.listRemoteObjects(ctx, false)
	if err != nil {
		return RemoteSnapshotCatalog{}, err
	}
	catalog := RemoteSnapshotCatalog{Backend: t.Backend, Entries: make([]RemoteSnapshotEntry, 0, len(objects))}
	for key, files := range objects {
		if !files.manifest {
			continue
		}
		t.BackupID = key.id
		entry := RemoteSnapshotEntry{ID: key.id, ManifestSHA256: key.checksum, Status: "manifest_unverified"}
		_, meta, err := t.fetchManifest(ctx, key.checksum)
		if ctx.Err() != nil {
			return RemoteSnapshotCatalog{}, ctx.Err()
		}
		if err == nil && namePattern.MatchString(meta.Engine) {
			entry.Bytes, entry.Engine, entry.CreatedAt = meta.Bytes, meta.Engine, &meta.CreatedAt
			if meta.Engine == panelSnapshotEngine && sqlNamePattern.MatchString(meta.AdmissionArchiveDatabase) {
				entry.AdmissionArchiveDatabase = meta.AdmissionArchiveDatabase
			}
			entry.Status = "payload_missing"
			if files.payload {
				entry.Status = "payload_listed"
			}
		}
		catalog.Entries = append(catalog.Entries, entry)
	}
	slices.SortFunc(catalog.Entries, func(a, b RemoteSnapshotEntry) int {
		var left, right time.Time
		if a.CreatedAt != nil {
			left = *a.CreatedAt
		}
		if b.CreatedAt != nil {
			right = *b.CreatedAt
		}
		return cmp.Or(right.Compare(left), cmp.Compare(a.ID, b.ID), cmp.Compare(a.ManifestSHA256, b.ManifestSHA256))
	})
	return catalog, nil
}

func readRemoteSnapshotListing(data []byte, backupID string) (map[remoteSnapshotKey]remoteSnapshotObjects, error) {
	objects := make(map[remoteSnapshotKey]remoteSnapshotObjects)
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = 1
	reader.ReuseRecord = true
	for {
		fields, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return objects, nil
		}
		if err != nil {
			return nil, errSnapshotTransfer
		}
		id, relative := backupID, fields[0]
		if id == "" {
			id, relative, _ = strings.Cut(relative, "/")
		}
		digest, filename, _ := strings.Cut(relative, "/")
		if !namePattern.MatchString(id) || !hexDigestPattern.MatchString(digest) {
			continue
		}
		key := remoteSnapshotKey{id: id, checksum: digest}
		files := objects[key]
		switch filename {
		case "manifest.json":
			files.manifest = true
		case "payload":
			files.payload = true
		case remoteRetirementFile:
			files.retirement = true
		default:
			continue
		}
		objects[key] = files
		if len(objects) > maxRemoteSnapshotCandidates {
			return nil, errRemoteSnapshotCatalogLimit
		}
	}
}

// VerifyRemoteSnapshot verifies the manifest and streams its encrypted remote payload without creating a local snapshot.
func VerifyRemoteSnapshot(ctx context.Context, profile, checksum string) (SnapshotTransferReceipt, error) {
	if !hexDigestPattern.MatchString(checksum) {
		return SnapshotTransferReceipt{}, errSnapshotTransfer
	}
	t, err := loadSnapshotTransfer(ctx, profile, false, true)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	_, meta, err := t.fetchManifest(ctx, checksum)
	if err != nil {
		if ctx.Err() != nil {
			return SnapshotTransferReceipt{}, ctx.Err()
		}
		return SnapshotTransferReceipt{}, err
	}
	if err := t.verifyRemote(ctx, t.remotePath(checksum, "payload"), meta); err != nil {
		if ctx.Err() != nil {
			return SnapshotTransferReceipt{}, ctx.Err()
		}
		return SnapshotTransferReceipt{}, err
	}
	return SnapshotTransferReceipt{ID: meta.ID, ManifestSHA256: checksum, Bytes: meta.Bytes, Backend: t.Backend}, nil
}
