package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const pvcRecoveryReportName = "recovery-report.json"
const pvcRecoverySampleLimit = 1 << 20

type PVCRecoveryPolicy struct {
	RecoveryPointAt time.Time `json:"recovery_point_at"`
	FailureAt       time.Time `json:"failure_at"`
	MaxRPOMS        *int64    `json:"max_rpo_ms"`
	MaxRTOMS        int64     `json:"max_rto_ms"`
	Sample          string    `json:"sample"`
	SampleSHA256    string    `json:"sample_sha256"`
}

type PVCRecoveryPlan struct {
	Source            PVCFileClaim `json:"source"`
	Target            PVCFileClaim `json:"target"`
	Name              string       `json:"name"`
	BackupID          string       `json:"backup_id"`
	NewDirectory      string       `json:"new_directory"`
	ManifestSHA256    string       `json:"manifest_sha256"`
	PayloadSHA256     string       `json:"payload_sha256"`
	PayloadBytes      int64        `json:"payload_bytes"`
	Sample            string       `json:"sample"`
	SampleSHA256      string       `json:"sample_sha256"`
	RecoveryPointAt   time.Time    `json:"recovery_point_at"`
	FailureAt         time.Time    `json:"failure_at"`
	MaxRPOMS          int64        `json:"max_rpo_ms"`
	MaxRTOMS          int64        `json:"max_rto_ms"`
	ArchiveVerified   bool         `json:"archive_verified,omitempty"`
	CatalogGeneration string       `json:"catalog_generation,omitempty"`
}

func (p PVCRecoveryPlan) Valid() bool {
	return p.Source.valid() && p.Target.valid() && p.Source.UID != p.Target.UID &&
		(p.Source.ClusterUID != p.Target.ClusterUID || p.Source.Namespace != p.Target.Namespace || p.Source.Claim != p.Target.Claim) &&
		namePattern.MatchString(p.Name) && namePattern.MatchString(p.BackupID) && namePattern.MatchString(p.NewDirectory) &&
		hexDigestPattern.MatchString(p.ManifestSHA256) && hexDigestPattern.MatchString(p.PayloadSHA256) &&
		p.PayloadBytes > 0 && p.PayloadBytes <= maxSnapshotBytes && validPVCFilePath(p.Sample) && hexDigestPattern.MatchString(p.SampleSHA256) &&
		!p.RecoveryPointAt.IsZero() && !p.FailureAt.Before(p.RecoveryPointAt) && p.MaxRPOMS >= 0 && p.MaxRTOMS > 0 &&
		p.RecoveryPointAt.Location() == time.UTC && p.FailureAt.Location() == time.UTC && p.validCatalogGeneration()
}

type PVCRecoveryReport struct {
	Format        int       `json:"format_version"`
	OperationID   string    `json:"operation_id"`
	PlanSHA256    string    `json:"plan_sha256"`
	TargetUID     string    `json:"target_uid"`
	PayloadSHA256 string    `json:"payload_sha256"`
	SampleSHA256  string    `json:"sample_sha256"`
	ReadBackAt    time.Time `json:"read_back_at"`
	ObservedRPOMS int64     `json:"observed_rpo_ms"`
	ObservedRTOMS int64     `json:"observed_rto_ms"`
	ObjectivesMet bool      `json:"objectives_met"`
}

func (p PVCRecoveryPlan) Report(operation, fingerprint string, readBack time.Time) (PVCRecoveryReport, bool) {
	if !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) || !readBack.After(p.FailureAt) {
		return PVCRecoveryReport{}, false
	}
	rpo, rto := recoveryMillis(p.FailureAt.Sub(p.RecoveryPointAt)), recoveryMillis(readBack.Sub(p.FailureAt))
	return PVCRecoveryReport{Format: 1, OperationID: operation, PlanSHA256: fingerprint, TargetUID: p.Target.UID,
		PayloadSHA256: p.PayloadSHA256, SampleSHA256: p.SampleSHA256, ReadBackAt: readBack.UTC(),
		ObservedRPOMS: rpo, ObservedRTOMS: rto, ObjectivesMet: rpo <= p.MaxRPOMS && rto <= p.MaxRTOMS}, true
}

type pvcRecovery struct {
	profile  PVCFileProfile
	plan     PVCRecoveryPlan
	snapshot SnapshotManifest
	mount    workspaceBoundary
	verify   func() error
}

func withPVCRecovery(ctx context.Context, profile string, console bool, fn func(pvcRecovery) error) error {
	var p PVCFileProfile
	if err := readPVCFileProfile(profile, &p); err != nil {
		return err
	}
	plan, meta, err := p.recoveryPlan(console)
	if err != nil {
		return err
	}
	mount, verify, closeClient, err := p.openMount(ctx, true)
	if err != nil {
		return err
	}
	defer closeClient()
	return fn(pvcRecovery{profile: p, plan: plan, snapshot: meta, mount: mount, verify: verify})
}

func (p PVCFileProfile) recoveryPlan(console bool) (PVCRecoveryPlan, SnapshotManifest, error) {
	claim, ok := p.transferClaim(true)
	if !ok || p.Recovery == nil || p.Recovery.MaxRPOMS == nil || console && !p.ConsoleRecovery ||
		!namePattern.MatchString(p.Name) || !namePattern.MatchString(p.BackupID) ||
		privateDirectory(p.Repository) != nil || !validUnitPath(p.Mount) || p.Mount == "/" ||
		!disjointSnapshotLocations(p.Repository, p.Mount) || p.Kubernetes.IdentityUID != claim.ClusterUID {
		return PVCRecoveryPlan{}, SnapshotManifest{}, errPVCFiles
	}
	meta, err := p.pinnedSnapshot()
	if err != nil {
		return PVCRecoveryPlan{}, SnapshotManifest{}, err
	}
	policy := p.Recovery
	plan := PVCRecoveryPlan{Source: p.Source, Target: *p.Target, Name: p.Name, BackupID: p.BackupID,
		NewDirectory: p.NewDirectory, ManifestSHA256: p.ManifestSHA, PayloadSHA256: meta.SHA256, PayloadBytes: meta.Bytes,
		Sample: policy.Sample, SampleSHA256: policy.SampleSHA256, RecoveryPointAt: policy.RecoveryPointAt.UTC(),
		FailureAt: policy.FailureAt.UTC(), MaxRPOMS: *policy.MaxRPOMS, MaxRTOMS: policy.MaxRTOMS}
	if !plan.Valid() || plan.RecoveryPointAt.After(meta.CreatedAt) || meta.CreatedAt.After(plan.FailureAt) || plan.FailureAt.After(time.Now()) {
		return PVCRecoveryPlan{}, SnapshotManifest{}, errPVCFiles
	}
	if console {
		plan.CatalogGeneration, err = plan.catalogGeneration()
	}
	return plan, meta, err
}

func PlanPVCRecovery(ctx context.Context, profile string) (PVCRecoveryPlan, error) {
	return planPVCRecovery(ctx, profile, false)
}

func planPVCRecovery(ctx context.Context, profile string, console bool) (PVCRecoveryPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Minute)
	defer cancel()
	var plan PVCRecoveryPlan
	err := withPVCRecovery(ctx, profile, console, func(d pvcRecovery) error {
		if _, err := os.Lstat(d.destination()); !errors.Is(err, os.ErrNotExist) {
			return errPVCFiles
		}
		meta, payload, err := openSnapshot(d.profile.Repository, d.plan.BackupID)
		if err != nil {
			return err
		}
		if meta != d.snapshot {
			return errors.Join(errPVCFiles, payload.Close())
		}
		if err := errors.Join(verifyPVCRecoveryArchive(ctx, payload, d.plan), payload.Close()); err != nil {
			return err
		}
		if err := d.checkMount(); err != nil {
			return err
		}
		if _, err := os.Lstat(d.destination()); !errors.Is(err, os.ErrNotExist) {
			return errPVCFiles
		}
		plan = d.plan
		plan.ArchiveVerified = true
		return nil
	})
	return plan, err
}

func ExecutePVCRecovery(ctx context.Context, profile, operation, fingerprint string, approved PVCRecoveryPlan,
	execute bool, authorize func(context.Context) error) (PVCRecoveryReport, bool, error) {
	var report PVCRecoveryReport
	var dispatched bool
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	err := withPVCRecovery(ctx, profile, approved.CatalogGeneration != "", func(d pvcRecovery) error {
		// Verification is preflight evidence. Execution independently checks the archive during extraction.
		expected := approved
		expected.ArchiveVerified = false
		if d.plan != expected || !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) {
			return errPVCFiles
		}
		if !execute {
			var err error
			report, err = d.observe(ctx, operation, fingerprint)
			return err
		}
		if authorize == nil {
			return errPVCFiles
		}
		gate := authorize
		if approved.CatalogGeneration != "" {
			gate = func(ctx context.Context) error {
				if err := authorize(ctx); err != nil {
					return err
				}
				var current PVCFileProfile
				if err := readPVCFileProfile(profile, &current); err != nil {
					return err
				}
				plan, _, err := current.recoveryPlan(true)
				if err != nil || plan != expected {
					return errors.Join(errPVCFiles, err)
				}
				return nil
			}
		}
		if _, err := os.Lstat(d.destination()); !errors.Is(err, os.ErrNotExist) {
			return errPVCFiles
		}
		if err := d.checkMount(); err != nil {
			return err
		}
		if err := gate(ctx); err != nil {
			return err
		}
		if err := d.checkMount(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		dispatched = true
		var err error
		report, err = d.restore(ctx, operation, fingerprint, gate)
		return err
	})
	return report, dispatched, err
}

func (d pvcRecovery) destination() string { return filepath.Join(d.profile.Mount, d.plan.NewDirectory) }

func (d pvcRecovery) checkMount() error {
	current, err := verifyPVCMount(d.profile.Mount)
	if err != nil || current != d.mount {
		return errPVCFiles
	}
	return d.verify()
}

func (d pvcRecovery) restore(ctx context.Context, operation, fingerprint string, authorize func(context.Context) error) (_ PVCRecoveryReport, retErr error) {
	stage, err := os.MkdirTemp(d.profile.Mount, ".pvc-recovery-")
	if err != nil {
		return PVCRecoveryReport{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	if err := restoreFileSnapshot(ctx, d.profile.Repository, d.plan.BackupID, filepath.Join(stage, "data"), validPVCFilePath,
		func(meta SnapshotManifest) bool { return meta == d.snapshot }, d.checkMount); err != nil {
		return PVCRecoveryReport{}, err
	}
	if err := d.checkMount(); err != nil {
		return PVCRecoveryReport{}, err
	}
	if err := authorize(ctx); err != nil {
		return PVCRecoveryReport{}, err
	}
	if err := d.checkMount(); err != nil {
		return PVCRecoveryReport{}, err
	}
	if err := d.readSample(ctx, stage); err != nil {
		return PVCRecoveryReport{}, err
	}
	report, valid := d.plan.Report(operation, fingerprint, time.Now().UTC())
	if !valid {
		return PVCRecoveryReport{}, errPVCFiles
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return PVCRecoveryReport{}, err
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return PVCRecoveryReport{}, err
	}
	if err := errors.Join(publishSiteContent(root, pvcRecoveryReportName, raw), root.Close()); err != nil {
		return PVCRecoveryReport{}, err
	}
	if err := ctx.Err(); err != nil {
		return PVCRecoveryReport{}, err
	}
	if err := publishSnapshotDirectory(stage, d.destination()); err != nil {
		return PVCRecoveryReport{}, err
	}
	return report, nil
}

func (d pvcRecovery) observe(ctx context.Context, operation, fingerprint string) (PVCRecoveryReport, error) {
	var report PVCRecoveryReport
	if err := d.readSample(ctx, d.destination()); err != nil {
		return report, err
	}
	raw, err := readPrivate(filepath.Join(d.destination(), pvcRecoveryReportName), 4096)
	if err != nil || decodeSiteJSON(raw, &report) != nil {
		return PVCRecoveryReport{}, errPVCFiles
	}
	expected, ok := d.plan.Report(operation, fingerprint, report.ReadBackAt)
	if !ok || expected != report || report.ReadBackAt.After(time.Now()) {
		return PVCRecoveryReport{}, errPVCFiles
	}
	return report, d.checkMount()
}

func (d pvcRecovery) readSample(ctx context.Context, dir string) (retErr error) {
	if !canonicalPrivateRecoveryDir(dir) || !canonicalPrivateRecoveryDir(filepath.Join(dir, "data")) {
		return errPVCFiles
	}
	root, err := os.OpenRoot(filepath.Join(dir, "data"))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	name := filepath.FromSlash(d.plan.Sample)
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() > pvcRecoverySampleLimit {
		return errPVCFiles
	}
	file, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(before, actual) || d.mount.check(file) != nil {
		return errPVCFiles
	}
	raw, err := io.ReadAll(io.LimitReader(file, pvcRecoverySampleLimit+1))
	if err != nil || ctx.Err() != nil || int64(len(raw)) != actual.Size() || sum(raw) != d.plan.SampleSHA256 {
		return errPVCFiles
	}
	latest, err := root.Lstat(name)
	if err != nil || !os.SameFile(actual, latest) || workspaceRangeRevision(actual) != workspaceRangeRevision(latest) {
		return errors.Join(errPVCFiles, err)
	}
	return nil
}
