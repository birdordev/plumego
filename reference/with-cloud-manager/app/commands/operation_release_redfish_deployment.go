package commands

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releaseRedfishDeploymentCase struct {
	releaseRedfishChangeCase
	StageCase    string `json:"stage_case"`
	DeploymentID string `json:"deployment_id"`
	ImageSHA256  string `json:"image_sha256"`
	Installer    string `json:"installer_id"`
}

func (c releaseRedfishDeploymentCase) valid() bool {
	return releaseIdentifier(c.StageCase) && releaseIdentifier(c.DeploymentID) &&
		validReleaseHex(c.ImageSHA256, 32) && releaseIdentifier(c.Installer)
}

func validReleaseRedfishDeploymentPairs(cases []operationReleaseCase) bool {
	byName := make(map[string]operationReleaseCase, len(cases))
	for _, c := range cases {
		byName[c.Name] = c
	}
	usedStages, usedDeployments := make(map[string]bool), make(map[string]bool)
	for _, c := range cases {
		d := c.RedfishDeployment
		if d == nil {
			continue
		}
		stage := byName[d.StageCase]
		if stage.RedfishPXE == nil || stage.Action != provider.StageBareMetalPXE || stage.ExpectedStatus != "succeeded" ||
			stage.Target == nil || c.Target == nil || *stage.Target != *c.Target || stage.Account != c.Account || stage.Region != c.Region ||
			stage.Provider != c.Provider || stage.ProviderAPIVersion != c.ProviderAPIVersion ||
			stage.RedfishPXE.ServiceUUID != d.ServiceUUID || stage.RedfishPXE.BIOSVersion != d.BIOSVersion ||
			!slices.Equal(stage.RedfishPXE.BMCFirmware, d.BMCFirmware) ||
			usedStages[d.StageCase] || usedDeployments[d.DeploymentID] {
			return false
		}
		usedStages[d.StageCase], usedDeployments[d.DeploymentID] = true, true
	}
	return true
}

type releaseRedfishDeploymentArchive struct {
	releaseRedfishChangeArchive
	Installation releaseArtifact `json:"installation"`
}

func (a releaseRedfishDeploymentArchive) valid() bool {
	return a.releaseRedfishChangeArchive.valid() && a.Installation.valid()
}

type releaseRedfishDeploymentResult struct {
	Boot               releaseRedfishChangeResult `json:"boot"`
	StageCase          string                     `json:"stage_case"`
	DeploymentID       string                     `json:"deployment_id"`
	InstallationSHA256 string                     `json:"installation_sha256"`
	RecordedAt         *time.Time                 `json:"recorded_at,omitempty"`
	Issue              string                     `json:"issue,omitempty"`
	Passed             bool                       `json:"passed"`
}

type releaseRedfishDeploymentCheck struct {
	project   *url.URL
	token     string
	transport http.RoundTripper
	policy    operationReleasePolicy
}

func (v releaseRedfishDeploymentCheck) verify(ctx context.Context, archive releaseArchive, records map[string]operationEvidenceRecord,
	verified map[string]releaseVerifiedOperation, report *operationReleaseReport) {
	if !slices.ContainsFunc(report.Cases, func(c operationReleaseResult) bool { return c.RedfishDeployment != nil }) {
		return
	}
	cases := make(map[string]*operationReleaseResult, len(report.Cases))
	for i := range report.Cases {
		c := &report.Cases[i]
		cases[c.Case.Name] = c
	}
	for i := range report.Cases {
		c := &report.Cases[i]
		if c.RedfishDeployment == nil || !c.Passed {
			continue
		}
		plan := c.Case.RedfishDeployment
		stage := cases[plan.StageCase]
		files := records[c.Case.Name].RedfishDeployment
		boot := verified[c.Case.Name]
		result := c.RedfishDeployment
		switch {
		case !releaseRedfishDeploymentStageMatches(stage, result.Boot.beforeStartedAt, verified[plan.StageCase], boot):
			result.Issue = "redfish_deployment_stage_unverified"
		case !archive.verify(files.Installation):
			result.Issue = "redfish_deployment_installation_unverified"
		default:
			result.RecordedAt, result.Issue = v.verifyReceipt(ctx, plan, files.Installation.SHA256, boot, stage.Operation)
		}
		result.Passed = result.Issue == ""
		if !result.Passed {
			c.Issues = append(c.Issues, result.Issue)
			c.Passed, report.Passed = false, false
		}
	}
}

func releaseRedfishDeploymentStageMatches(stage *operationReleaseResult, bootObservationStart time.Time, staged, boot releaseVerifiedOperation) bool {
	if stage == nil || !stage.Passed || stage.RedfishPXE == nil || !stage.RedfishPXE.Passed ||
		stage.RedfishPXE.AfterCheckedAt == nil || stage.RedfishPXE.AfterCheckedAt.After(bootObservationStart) {
		return false
	}
	a, b := staged.operation.BareMetalPXEAdmission, boot.operation.BareMetalPowerAdmission
	return a != nil && b != nil && a.CredentialRevision == b.CredentialRevision && a.OwnershipRevision == b.OwnershipRevision &&
		a.CurrentRemoteIdentity == b.CurrentRemoteIdentity
}

func (v releaseRedfishDeploymentCheck) verifyReceipt(ctx context.Context, plan *releaseRedfishDeploymentCase, digest string,
	boot releaseVerifiedOperation, stageID string) (*time.Time, string) {
	target := v.project.JoinPath("bare-metal", "deployments", url.PathEscape(plan.DeploymentID))
	var receipt operations.BareMetalDeployment
	if !readReleaseAPI(ctx, target, v.token, v.transport, &receipt) {
		return nil, "redfish_deployment_receipt_unverified"
	}
	op := boot.operation
	summary := op.BareMetalDeployment.Deployment
	expected := operations.BareMetalDeploymentInput{StageOperation: stageID, BootOperation: op.ID,
		ImageSHA256: plan.ImageSHA256, Installer: plan.Installer}
	if receipt.ID != plan.DeploymentID || receipt.BareMetalDeploymentInput != expected || summary.BareMetalDeploymentInput != expected ||
		receipt.Account != op.Account || receipt.Site != op.Region || receipt.SystemID != op.AssetID || summary.Account != receipt.Account ||
		summary.Site != receipt.Site || summary.SystemID != receipt.SystemID {
		return nil, "redfish_deployment_binding_unverified"
	}
	if receipt.State != "installed" || summary.State != "installed" || receipt.EvidenceSHA256 != digest || summary.EvidenceSHA256 != digest ||
		receipt.RecordedAt == nil || summary.RecordedAt == nil || !summary.RecordedAt.Equal(*receipt.RecordedAt) ||
		!summary.CreatedAt.Equal(receipt.CreatedAt) || !summary.ExpiresAt.Equal(receipt.ExpiresAt) {
		return nil, "redfish_deployment_receipt_unverified"
	}
	if receipt.CreatedAt.Before(op.CreatedAt) || receipt.CreatedAt.After(boot.approvalEvent.RecordedAt) ||
		receipt.RecordedAt.Before(boot.terminalEvent.RecordedAt) || !receipt.RecordedAt.Before(receipt.ExpiresAt) ||
		receipt.RecordedAt.After(v.policy.Until) {
		return nil, "redfish_deployment_window_unverified"
	}
	return receipt.RecordedAt, ""
}
