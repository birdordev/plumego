package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	lnmpProvisionIdentity = "operation.json"
	lnmpProvisionRelease  = "release.json"
	lnmpProvisionApproval = "release-approval.json"
)

type NativeLNMPProvisionResult struct {
	Operation    string                      `json:"operation_id"`
	PlanSHA256   string                      `json:"plan_sha256"`
	Phase        string                      `json:"phase"`
	Database     *NativeLNMPDatabaseEvidence `json:"database,omitempty"`
	ReleaseState string                      `json:"release_state,omitempty"`
	Release      *NativeLNMPReleaseEvidence  `json:"release,omitempty"`
}

// NativeLNMPProvisionEvidence binds an active site and its initialized database to a single operation.
type NativeLNMPProvisionEvidence struct {
	Database NativeLNMPDatabaseEvidence `json:"database"`
	Release  NativeLNMPReleaseEvidence  `json:"release"`
}

func (p NativeLNMPProvisionPlan) AcceptsEvidence(operation string, proof NativeLNMPProvisionEvidence) bool {
	return proof.Database.Version == 1 && proof.Database.Operation == provisionJobName(operation) &&
		proof.Database.PlanSHA256 == p.Database.SHA256 && hexDigestPattern.MatchString(proof.Database.DirectorySHA256) &&
		hexDigestPattern.MatchString(proof.Database.MySQLServerSHA256) && proof.Release.Version == p.Version &&
		proof.Release.ArtifactSHA256 == p.ReleaseArtifactSHA && hexDigestPattern.MatchString(proof.Release.RuntimeSHA256) &&
		!proof.Release.UnitsWithdrawn && (proof.Release.NginxRevision == "" || hexDigestPattern.MatchString(proof.Release.NginxRevision))
}

func ExecuteNativeLNMPProvision(ctx context.Context, profile, operation string, approved NativeLNMPProvisionPlan,
	authorize func(context.Context) error,
) (_ NativeLNMPProvisionResult, retErr error) {
	result := NativeLNMPProvisionResult{Operation: operation, PlanSHA256: approved.SHA256, Phase: "preflight"}
	if !approved.Valid() || !identifier(operation) || authorize == nil {
		return result, errNativeLNMPProvision
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Minute)
	defer cancel()
	site, err := loadNativeLNMPProvision(profile)
	if err != nil {
		return result, err
	}
	journal, lock, err := lockDeliveryDirectory(ctx, site.config.Journal, errNativeLNMPProvision)
	if err != nil {
		return result, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), journal.Close()) }()
	check := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := loadNativeLNMPProvision(profile)
		if err != nil {
			return err
		}
		return current.verifyProfile(approved)
	}
	if err := check(ctx); err != nil {
		return result, err
	}
	gate := func(ctx context.Context) error {
		if err := authorize(ctx); err != nil {
			return err
		}
		return check(ctx)
	}
	if err := gate(ctx); err != nil {
		return result, err
	}
	jobName := provisionJobName(operation)
	if err := journal.Mkdir(jobName, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return result, err
	}
	job, err := openProvisionJob(journal, jobName)
	if err != nil {
		return result, err
	}
	defer func() { retErr = errors.Join(retErr, job.Close()) }()
	if err := retainProvisionIdentity(job, operation, approved.SHA256, true); err != nil {
		return result, err
	}
	if err := lock.Sync(); err != nil {
		return result, err
	}

	result.Phase = "packages"
	if err := ObserveNativeLNMPPackagePlan(ctx, site.config.Packages, approved.Packages); err != nil {
		if _, err := ExecuteNativeLNMPPackagePlan(ctx, site.config.Packages, approved.Packages, gate); err != nil {
			return result, err
		}
	}
	afterPackages := func(ctx context.Context) error {
		if err := gate(ctx); err != nil {
			return err
		}
		return ObserveNativeLNMPPackagePlan(ctx, site.config.Packages, approved.Packages)
	}
	result.Phase = "database"
	evidence, err := site.provisionDatabase(ctx, jobName, approved.Database, afterPackages)
	if err != nil {
		return result, err
	}
	result.Database = &evidence
	afterDatabase := func(ctx context.Context) error {
		if err := afterPackages(ctx); err != nil {
			return err
		}
		current, err := ObserveNativeLNMPDatabase(ctx, site.config.Database, jobName, approved.Database.SHA256)
		if err != nil || current != evidence {
			return errors.Join(errNativeLNMPProvision, err)
		}
		return nil
	}
	result.Phase = "bundle"
	if _, err := os.Lstat(site.config.Bundle); errors.Is(err, os.ErrNotExist) {
		if err := afterDatabase(ctx); err != nil {
			return result, err
		}
		if _, err := PrepareNativeLNMP(ctx, site.db.bootstrap.Site, site.config.Bundle); err != nil {
			return result, err
		}
	} else if err != nil {
		return result, err
	}
	if _, err := site.release.Candidate.load(ctx); err != nil {
		return result, err
	}
	result.Phase = "release"
	return site.provisionRelease(ctx, job, result, afterDatabase)
}

func (p nativeLNMPProvision) provisionDatabase(ctx context.Context, jobName string, plan NativeLNMPDatabasePlan,
	authorize func(context.Context) error,
) (NativeLNMPDatabaseEvidence, error) {
	if _, err := os.Lstat(p.db.site.MySQLData); errors.Is(err, os.ErrNotExist) {
		evidence, _, err := ExecuteNativeLNMPDatabase(ctx, p.config.Database, jobName, plan, authorize)
		return evidence, err
	} else if err != nil {
		return NativeLNMPDatabaseEvidence{}, err
	}
	return ObserveNativeLNMPDatabase(ctx, p.config.Database, jobName, plan.SHA256)
}

func (p nativeLNMPProvision) provisionRelease(ctx context.Context, job *os.Root, result NativeLNMPProvisionResult,
	authorize func(context.Context) error,
) (NativeLNMPProvisionResult, error) {
	if err := retainProvisionJSON(job, lnmpProvisionRelease, p.release, true); err != nil {
		return result, err
	}
	releasePath := filepath.Join(job.Name(), lnmpProvisionRelease)
	var approval NativeLNMPApproval
	if _, err := job.Lstat(lnmpProvisionApproval); errors.Is(err, os.ErrNotExist) {
		approval, err = PlanNativeLNMPApproval(ctx, releasePath, "deploy")
		if err != nil {
			return result, err
		}
		if err := retainProvisionJSON(job, lnmpProvisionApproval, approval, true); err != nil {
			return result, err
		}
	} else {
		if err != nil {
			return result, err
		}
		if err := DecodeFile(filepath.Join(job.Name(), lnmpProvisionApproval), &approval); err != nil {
			return result, err
		}
		state, _, evidence, err := ExecuteNativeLNMPApproval(ctx, releasePath, approval, false, nil)
		result.ReleaseState, result.Release = state, evidence
		if err != nil {
			return result, err
		}
		if state == "active" {
			result.Phase = "active"
			return result, nil
		}
		if state != NativeLNMPInstallAbsent {
			return result, errNativeLNMPProvision
		}
	}
	state, _, evidence, err := ExecuteNativeLNMPApproval(ctx, releasePath, approval, true, authorize)
	result.ReleaseState, result.Release = state, evidence
	if err == nil && state == "active" {
		result.Phase = "active"
	}
	return result, err
}

func provisionJobName(operation string) string {
	return "lnmp-" + sum([]byte(operation))[:48]
}

func openProvisionJob(journal *os.Root, name string) (*os.Root, error) {
	meta, err := journal.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !meta.IsDir() || meta.Mode().Perm()&0077 != 0 || !lnmpRootOwned(meta) {
		return nil, errNativeLNMPProvision
	}
	job, err := journal.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	actual, err := job.Stat(".")
	if err != nil || !os.SameFile(meta, actual) {
		return nil, errors.Join(errNativeLNMPProvision, err, job.Close())
	}
	return job, nil
}

func retainProvisionIdentity(job *os.Root, operation, fingerprint string, create bool) error {
	return retainProvisionJSON(job, lnmpProvisionIdentity, struct {
		Operation string `json:"operation_id"`
		SHA256    string `json:"plan_sha256"`
	}{operation, fingerprint}, create)
}

func retainProvisionJSON(job *os.Root, name string, value any, create bool) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if _, err := job.Lstat(name); err != nil {
		if create && errors.Is(err, os.ErrNotExist) {
			return publishSiteContent(job, name, raw)
		}
		return err
	}
	existing, err := readPrivate(filepath.Join(job.Name(), name), 64<<10)
	if err != nil || !bytes.Equal(raw, existing) {
		return errors.Join(errNativeLNMPProvision, err)
	}
	return nil
}

// ObserveNativeLNMPProvision reads the durable checkpoint and the current site state.
func ObserveNativeLNMPProvision(ctx context.Context, profile, operation string, approved NativeLNMPProvisionPlan) (_ NativeLNMPProvisionResult, retErr error) {
	result := NativeLNMPProvisionResult{Operation: operation, PlanSHA256: approved.SHA256, Phase: "preflight"}
	if !approved.Valid() || !identifier(operation) {
		return result, errNativeLNMPProvision
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	site, err := loadNativeLNMPProvision(profile)
	if err != nil {
		return result, err
	}
	if err := site.verifyProfile(approved); err != nil {
		return result, err
	}
	journal, err := os.OpenRoot(site.config.Journal)
	if err != nil {
		return result, err
	}
	defer func() { retErr = errors.Join(retErr, journal.Close()) }()
	jobName := provisionJobName(operation)
	job, err := openProvisionJob(journal, jobName)
	if err != nil {
		return result, err
	}
	defer func() { retErr = errors.Join(retErr, job.Close()) }()
	if err := retainProvisionIdentity(job, operation, approved.SHA256, false); err != nil {
		return result, err
	}
	result.Phase = "packages"
	if err := ObserveNativeLNMPPackagePlan(ctx, site.config.Packages, approved.Packages); err != nil {
		return result, err
	}
	result.Phase = "database"
	evidence, err := ObserveNativeLNMPDatabase(ctx, site.config.Database, jobName, approved.Database.SHA256)
	if err != nil {
		return result, err
	}
	result.Database = &evidence
	result.Phase = "bundle"
	if _, err := site.release.Candidate.load(ctx); err != nil {
		return result, err
	}
	result.Phase = "release"
	if err := retainProvisionJSON(job, lnmpProvisionRelease, site.release, false); err != nil {
		return result, err
	}
	var approval NativeLNMPApproval
	if err := DecodeFile(filepath.Join(job.Name(), lnmpProvisionApproval), &approval); err != nil {
		return result, err
	}
	state, _, release, err := ExecuteNativeLNMPApproval(ctx, filepath.Join(job.Name(), lnmpProvisionRelease), approval, false, nil)
	result.ReleaseState, result.Release = state, release
	if err == nil && state == "active" {
		result.Phase = "active"
	}
	return result, err
}
