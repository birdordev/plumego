package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/provider"
)

type PullArchiveEvidence struct {
	Version             int                 `json:"version"`
	Tenant              string              `json:"tenant"`
	Project             string              `json:"project"`
	ObservationSHA256   string              `json:"observation_sha256"`
	ObservationVerified bool                `json:"observation_verified"`
	ArchiveSHA256       string              `json:"archive_sha256"`
	Generation          int64               `json:"generation,string"`
	ArchivedAt          time.Time           `json:"archived_at"`
	VerifiedAt          time.Time           `json:"verified_at"`
	RevisionText        string              `json:"revision_text"`
	Report              Report              `json:"report"`
	Objects             []PullArchiveObject `json:"objects"`
}

type PullArchiveObject struct {
	Number int    `json:"number"`
	Format string `json:"format"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

func pullArchiveDigest(objects []PullArchiveObject) string {
	data := []byte("plumego-billing-pull-archive-v1\n")
	for _, object := range objects {
		data = fmt.Appendf(data, "%d\t%s\t%d\t%s\n", object.Number, object.Format, object.Bytes, object.SHA256)
	}
	return digestOf(data)
}

func (s Store) VerifyPulledExport(ctx context.Context, key Key, observation string) (Report, error) {
	evidence, err := s.VerifyPulledExportEvidence(ctx, key, observation)
	return evidence.Report, err
}

func (s Store) VerifyPulledExportEvidence(ctx context.Context, key Key, observation string) (PullArchiveEvidence, error) {
	if !key.Valid() || !observationDigest.MatchString(observation) {
		return PullArchiveEvidence{}, ErrInvalid
	}
	var result PullArchiveEvidence
	err := dbutil.WithTransaction(ctx, s.db, readOnly(), func(tx *sql.Tx) error {
		bound, err := accountBinding(ctx, tx, key, false)
		if err != nil {
			return err
		}
		batch, err := readPulledBatch(ctx, tx, key, observation)
		if err != nil {
			return err
		}
		entry, err := findReport(ctx, tx, key, batch.revision)
		if err != nil || entry.id != batch.reportID {
			if err == nil || errors.Is(err, ErrNotFound) {
				return ErrCorrupt
			}
			return err
		}
		var manifest Manifest
		if json.Unmarshal(entry.manifest, &manifest) != nil || manifest.validate(key.Source) != nil || manifest.Provider != bound.provider {
			return ErrCorrupt
		}
		bill, err := batch.replay(ctx, tx, 0, nil)
		if err != nil {
			return err
		}
		prepared, err := prepareReport(ctx, key, manifest, bound.remote, bill.parts)
		if err != nil {
			if errors.Is(err, ErrInvalid) {
				return ErrCorrupt
			}
			return err
		}
		if prepared.digest != entry.report.Digest || prepared.rows != entry.report.Rows {
			return ErrCorrupt
		}
		report, err := loadReport(ctx, tx, entry)
		if err != nil {
			return err
		}
		if len(report.Parts) != len(prepared.parts) {
			return ErrCorrupt
		}
		if err := verifyProjection(ctx, tx, entry.id, prepared, report.Parts); err != nil {
			return err
		}
		result = PullArchiveEvidence{
			Version: 1, Tenant: key.Tenant, Project: key.Project, ObservationSHA256: observation,
			ObservationVerified: batch.profile != nil, ArchiveSHA256: pullArchiveDigest(bill.objects),
			Generation: batch.generation, ArchivedAt: batch.archivedAt.UTC(), VerifiedAt: batch.verifiedAt.UTC(),
			RevisionText: strconv.FormatInt(report.Revision, 10), Report: report, Objects: bill.objects,
		}
		return nil
	})
	if err != nil {
		return PullArchiveEvidence{}, err
	}
	return result, nil
}

type pulledBatchArchive struct {
	jobID, observation string
	reportID           string
	revision           int64
	generation         int64
	archivedAt         time.Time
	verifiedAt         time.Time
	completionDigest   sql.NullString
	completionRaw      []byte
	completionETag     string
	profile            *PullJob
	profileDigest      string
}

func readPulledBatch(ctx context.Context, tx *sql.Tx, key Key, observation string) (pulledBatchArchive, error) {
	batch := pulledBatchArchive{jobID: pullJobID(key), observation: observation}
	var region, bucket, reportProvider, completionKey string
	var profileRetained bool
	var profileRaw []byte
	err := tx.QueryRowContext(ctx, `SELECT r.revision,b.report_id,b.generation,b.created_at,statement_timestamp(),b.completion_sha256,b.completion_raw,
		b.region,b.bucket,r.provider,COALESCE(b.completion_key,''),COALESCE(b.completion_etag,''),b.profile_retained,b.profile_raw
		FROM cmp_billing_pull_batches AS b JOIN cmp_billing_reports AS r ON r.id=b.report_id
		WHERE (b.job_id,b.observation)=($1,$2)`, batch.jobID, observation).
		Scan(&batch.revision, &batch.reportID, &batch.generation, &batch.archivedAt, &batch.verifiedAt, &batch.completionDigest, &batch.completionRaw,
			&region, &bucket, &reportProvider, &completionKey, &batch.completionETag, &profileRetained, &profileRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return pulledBatchArchive{}, ErrNotFound
	}
	if err != nil {
		return pulledBatchArchive{}, err
	}
	if profileRetained != (profileRaw != nil) {
		return pulledBatchArchive{}, ErrCorrupt
	}
	if profileRetained {
		var profile PullJob
		if json.Unmarshal(profileRaw, &profile) != nil || profile.Key != key || profile.Generation != batch.generation ||
			profile.Region != region || profile.Bucket != bucket || profile.Manifest.Provider != reportProvider ||
			profile.CompletionManifest != completionKey || (completionKey != "") != batch.completionDigest.Valid {
			return pulledBatchArchive{}, ErrCorrupt
		}
		batch.profile, batch.profileDigest = &profile, digestOf(profileRaw)
	}
	return batch, nil
}

func verifyClosePullEvidence(ctx context.Context, tx *sql.Tx, key Key, reportID string, parts []Part,
	evidence *ClosePullEvidence, budget *archiveReplayBudget,
) error {
	batch, err := readPulledBatch(ctx, tx, key, evidence.ObservationSHA256)
	if errors.Is(err, ErrNotFound) {
		return ErrCorrupt
	}
	if err != nil {
		return err
	}
	if batch.reportID != reportID || evidence.CompletionSHA256 != "" &&
		(!batch.completionDigest.Valid || batch.completionDigest.String != evidence.CompletionSHA256) {
		return ErrCorrupt
	}
	expandedLimit := 0
	archivedParts := make(map[string]int, len(parts))
	for _, part := range parts {
		expandedLimit += part.Bytes
		archivedParts[part.Digest] = part.Bytes
	}
	bill, err := batch.replay(ctx, tx, expandedLimit, budget)
	if err != nil {
		return err
	}
	if len(bill.parts) != len(parts) || evidence.ArchiveSHA256 != "" && pullArchiveDigest(bill.objects) != evidence.ArchiveSHA256 {
		return ErrCorrupt
	}
	// Objects and ZIP members are read by path; ledger volumes are numbered by content digest.
	for _, raw := range bill.parts {
		digest := digestOf(raw)
		size, exists := archivedParts[digest]
		if !exists || size != len(raw) {
			return ErrCorrupt
		}
		delete(archivedParts, digest)
	}
	return nil
}

type replayedPullArchive struct {
	expandedBill
	objects []PullArchiveObject
}

func (batch pulledBatchArchive) replay(ctx context.Context, tx *sql.Tx, expandedLimit int, budget *archiveReplayBudget) (replayedPullArchive, error) {
	wireBytes := len(batch.completionRaw)
	bill := replayedPullArchive{expandedBill: expandedBill{limit: expandedLimit}}
	var observation pullObservation
	var expected map[string]string
	if batch.completionDigest.Valid {
		var err error
		expected, err = parseCompletionManifest(batch.completionRaw)
		if err != nil || digestOf(batch.completionRaw) != batch.completionDigest.String {
			return replayedPullArchive{}, ErrCorrupt
		}
		bill.objects = append(bill.objects, PullArchiveObject{Number: 0, Format: "sha256sums", Bytes: wireBytes, SHA256: batch.completionDigest.String})
		observation.completion = &pullCompletion{ObjectMeta: provider.ObjectMeta{ETag: batch.completionETag, Bytes: int64(wireBytes)}}
	}
	if budget != nil {
		var originalBytes int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(sum(octet_length(raw)),0) FROM cmp_billing_pull_objects
			WHERE (job_id,observation)=($1,$2)`, batch.jobID, batch.observation).Scan(&originalBytes); err != nil {
			return replayedPullArchive{}, err
		}
		if originalBytes+int64(wireBytes) > int64(budget.bytes) {
			return replayedPullArchive{}, ErrProjectCloseReplayLimit
		}
		budget.bytes -= int(originalBytes) + wireBytes
	}
	rows, err := tx.QueryContext(ctx, `SELECT object_no,object_key,format,entries,digest,etag,raw FROM cmp_billing_pull_objects
		WHERE (job_id,observation)=($1,$2) ORDER BY object_no`, batch.jobID, batch.observation)
	if err != nil {
		return replayedPullArchive{}, err
	}
	defer func() { _ = rows.Close() }()
	count := 0
	for rows.Next() {
		var object pulledObject
		var number int
		var digest string
		var entries []byte
		if err := rows.Scan(&number, &object.Key, &object.Format, &entries, &digest, &object.ETag, &object.raw); err != nil {
			return replayedPullArchive{}, err
		}
		count++
		wireBytes += len(object.raw)
		if number != count || wireBytes > MaxTotalBytes || json.Unmarshal(entries, &object.Entries) != nil ||
			!object.valid() || digestOf(object.raw) != digest {
			return replayedPullArchive{}, ErrCorrupt
		}
		if expected != nil {
			if expected[object.Key] != digest {
				return replayedPullArchive{}, ErrCorrupt
			}
			delete(expected, object.Key)
		}
		if batch.profile != nil {
			if count > len(batch.profile.Objects) {
				return replayedPullArchive{}, ErrCorrupt
			}
			configured := batch.profile.Objects[count-1]
			if configured.Key != object.Key || configured.Format != object.Format || !slices.Equal(configured.Entries, object.Entries) ||
				configured.SHA256 != "" && configured.SHA256 != digest {
				return replayedPullArchive{}, ErrCorrupt
			}
			observation.objects = append(observation.objects, pulledObject{PullObject: configured,
				ObjectMeta: provider.ObjectMeta{ETag: object.ETag, Bytes: int64(len(object.raw))}})
		}
		if err := bill.appendObject(ctx, object); err != nil {
			if ctx.Err() != nil {
				return replayedPullArchive{}, ctx.Err()
			}
			return replayedPullArchive{}, ErrCorrupt
		}
		bill.objects = append(bill.objects, PullArchiveObject{Number: number, Format: object.Format, Bytes: len(object.raw), SHA256: digest})
	}
	if err := rows.Err(); err != nil {
		return replayedPullArchive{}, err
	}
	if count == 0 || len(expected) != 0 {
		return replayedPullArchive{}, ErrCorrupt
	}
	if batch.profile != nil {
		digest, err := observation.observationDigest(batch.profileDigest)
		if err != nil || count != len(batch.profile.Objects) || digest != batch.observation {
			return replayedPullArchive{}, ErrCorrupt
		}
	}
	return bill, nil
}
