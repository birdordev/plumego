package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"with-cloud-manager/app/models"
)

type SiteQuarantineApprovalProfile struct {
	Name             string `json:"name"`
	Version          string `json:"version"`
	Tenant           string `json:"tenant"`
	Project          string `json:"project"`
	Connector        string `json:"connector"`
	IntegrityProfile string `json:"integrity_profile"`
	Vault            string `json:"vault"`
}

type SiteQuarantineIntent struct {
	Name, Version, Tenant, Project, Connector, ID, Path, ArtifactSHA256, BaselineSHA256 string
}

func (intent SiteQuarantineIntent) Valid() bool {
	return namePattern.MatchString(intent.Name) && versionPattern.MatchString(intent.Version) &&
		models.ValidRequestSegment(intent.Tenant) && models.ValidRequestSegment(intent.Project) && identifier(intent.Connector) && namePattern.MatchString(intent.ID) && validIntegrityTreePath(intent.Path) &&
		hexDigestPattern.MatchString(intent.ArtifactSHA256) && hexDigestPattern.MatchString(intent.BaselineSHA256)
}

func (intent SiteQuarantineIntent) Fingerprint() string {
	return sum([]byte(strings.Join([]string{"site-quarantine-approval-v1", intent.Name, intent.Version,
		intent.Tenant, intent.Project, intent.Connector, intent.ID, intent.Path, intent.ArtifactSHA256, intent.BaselineSHA256}, "\x00")))
}

func (p SiteQuarantineApprovalProfile) valid() bool {
	return namePattern.MatchString(p.Name) && versionPattern.MatchString(p.Version) &&
		models.ValidRequestSegment(p.Tenant) && models.ValidRequestSegment(p.Project) && identifier(p.Connector) &&
		safeAbsolute(p.IntegrityProfile) && safeAbsolute(p.Vault)
}

func PlanSiteQuarantine(ctx context.Context, profile SiteQuarantineApprovalProfile, id, path, digest string) (_ SiteQuarantineIntent, retErr error) {
	if !profile.valid() || !namePattern.MatchString(id) || !hexDigestPattern.MatchString(digest) {
		return SiteQuarantineIntent{}, errIntegrityQuarantine
	}
	q, err := openIntegrityQuarantine(ctx, profile.IntegrityProfile, profile.Vault)
	if err != nil {
		return SiteQuarantineIntent{}, err
	}
	defer func() { retErr = errors.Join(retErr, q.close()) }()
	if !q.covered(path) {
		return SiteQuarantineIntent{}, errIntegrityQuarantine
	}
	for _, suffix := range []string{".json", ".payload", ".sealed"} {
		if _, err := q.vault.Lstat(id + suffix); !errors.Is(err, os.ErrNotExist) {
			return SiteQuarantineIntent{}, errIntegrityQuarantine
		}
	}
	source, err := q.source(path)
	if err != nil {
		return SiteQuarantineIntent{}, err
	}
	defer func() { retErr = errors.Join(retErr, source.Close()) }()
	file, info, _, err := q.file(ctx, source, filepath.Base(path), digest)
	if err != nil {
		return SiteQuarantineIntent{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	return SiteQuarantineIntent{Name: profile.Name, Version: profile.Version, Tenant: profile.Tenant, Project: profile.Project, Connector: profile.Connector,
		ID: id, Path: path, ArtifactSHA256: digest, BaselineSHA256: q.approvalBaseline(info)}, nil
}

func ExecuteSiteQuarantine(ctx context.Context, profile SiteQuarantineApprovalProfile, intent SiteQuarantineIntent,
	execute bool, gate func(context.Context) error,
) (_ IntegrityQuarantineReceipt, dispatched bool, retErr error) {
	if !profile.valid() || !intent.Valid() || intent.Name != profile.Name || intent.Version != profile.Version ||
		intent.Tenant != profile.Tenant || intent.Project != profile.Project || intent.Connector != profile.Connector || execute && gate == nil {
		return IntegrityQuarantineReceipt{}, false, errIntegrityQuarantine
	}
	q, err := openIntegrityQuarantine(ctx, profile.IntegrityProfile, profile.Vault)
	if err != nil {
		return IntegrityQuarantineReceipt{}, false, err
	}
	defer func() { retErr = errors.Join(retErr, q.close()) }()
	fingerprint := intent.Fingerprint()
	if execute {
		return q.apply(ctx, intent.ID, intent.Path, intent.ArtifactSHA256, intent.BaselineSHA256, fingerprint, gate)
	}
	record, err := q.load(intent.ID)
	if err != nil {
		return IntegrityQuarantineReceipt{}, false, err
	}
	if record.Approval != fingerprint || record.Path != intent.Path || record.SHA256 != intent.ArtifactSHA256 {
		return IntegrityQuarantineReceipt{}, false, errIntegrityQuarantine
	}
	receipt, err := q.finish(ctx, record, false)
	return receipt, false, err
}

func (q *integrityQuarantine) approvalBaseline(info os.FileInfo) string {
	return sum([]byte(strings.Join([]string{q.scope, q.vaultPath, workspaceRangeRevision(info)}, "\x00")))
}
