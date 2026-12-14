package localruntime

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
)

const siteQuarantineKind = "site-file-quarantine"
const quarantineNotDispatched = "quarantine_not_dispatched"

type siteQuarantineManifest struct {
	Tenant    string `json:"tenant"`
	Project   string `json:"project"`
	Connector string `json:"connector"`
	ReceiptID string `json:"receipt_id"`
}

func PlanIntegrityQuarantine(ctx context.Context, profilePath, id, path, digest string) (OperationInput, error) {
	var profile delivery.SiteQuarantineApprovalProfile
	if err := delivery.DecodeFile(profilePath, &profile); err != nil {
		return OperationInput{}, err
	}
	intent, err := delivery.PlanSiteQuarantine(ctx, profile, id, path, digest)
	if err != nil {
		return OperationInput{}, err
	}
	manifest, err := json.Marshal(siteQuarantineManifest{Tenant: intent.Tenant, Project: intent.Project, Connector: intent.Connector, ReceiptID: intent.ID})
	if err != nil {
		return OperationInput{}, err
	}
	plan := OperationPlan{Kind: siteQuarantineKind, Target: intent.Name, Version: intent.Version,
		Action: "quarantine", Resource: intent.Path, SHA256: intent.Fingerprint(), ArtifactSHA256: intent.ArtifactSHA256,
		BaselineSHA256: intent.BaselineSHA256, Manifest: string(manifest)}
	if !plan.valid() {
		return OperationInput{}, ErrInvalid
	}
	return OperationInput{ID: id, Plan: plan}, nil
}

func (p OperationPlan) siteQuarantineIntent() (delivery.SiteQuarantineIntent, bool) {
	var manifest siteQuarantineManifest
	if p.Kind != siteQuarantineKind || p.Action != "quarantine" || p.Size != 0 ||
		p.Generation != "" || p.Source != "" || p.Origin != "" || len(p.Manifest) > 4096 ||
		json.Unmarshal([]byte(p.Manifest), &manifest) != nil || !validLabel.MatchString(manifest.Connector) {
		return delivery.SiteQuarantineIntent{}, false
	}
	canonical, err := json.Marshal(manifest)
	if err != nil || p.Manifest != string(canonical) {
		return delivery.SiteQuarantineIntent{}, false
	}
	intent := delivery.SiteQuarantineIntent{Name: p.Target, Version: p.Version, Tenant: manifest.Tenant, Project: manifest.Project, Connector: manifest.Connector,
		ID: manifest.ReceiptID, Path: p.Resource, ArtifactSHA256: p.ArtifactSHA256, BaselineSHA256: p.BaselineSHA256}
	return intent, intent.Valid() && p.SHA256 == intent.Fingerprint()
}

func (a agent) siteQuarantineOperation(ctx context.Context, op Operation, execute bool, gate operationGate) (string, bool, error) {
	intent, valid := op.Plan.siteQuarantineIntent()
	if !valid || intent.ID != op.ID || intent.Connector != a.id || a.projectScope != intent.Tenant+"\x00"+intent.Project {
		return "", false, operationError("plan", ErrInvalid)
	}
	if !execute && op.Status == operationUncertain && op.WriteAuthorizedAt == nil {
		return quarantineNotDispatched, false, nil
	}
	profile, err := selectQuarantineProfile(a.config.QuarantineApprovals, intent)
	if err != nil {
		return "", false, operationError("profile", err)
	}
	receipt, dispatched, err := delivery.ExecuteSiteQuarantine(ctx, profile, intent, execute, gate)
	if err != nil {
		return "", dispatched, operationError("quarantine", err)
	}
	if receipt.State != "isolated" {
		return "", dispatched, operationError("quarantine", errors.New("site quarantine could not be confirmed"))
	}
	return receipt.State, dispatched, nil
}

func selectQuarantineProfile(paths []string, intent delivery.SiteQuarantineIntent) (delivery.SiteQuarantineApprovalProfile, error) {
	var selected delivery.SiteQuarantineApprovalProfile
	for _, path := range paths {
		var profile delivery.SiteQuarantineApprovalProfile
		if err := delivery.DecodeFile(path, &profile); err != nil {
			return selected, err
		}
		if profile.Name != intent.Name || profile.Version != intent.Version || profile.Connector != intent.Connector ||
			profile.Tenant != intent.Tenant || profile.Project != intent.Project {
			continue
		}
		if selected.Name != "" {
			return selected, ErrConflict
		}
		selected = profile
	}
	if selected.Name == "" {
		return selected, ErrMissing
	}
	return selected, nil
}
