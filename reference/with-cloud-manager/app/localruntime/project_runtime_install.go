package localruntime

import (
	"context"
	"encoding/json"

	"with-cloud-manager/app/delivery"
)

const projectRuntimeInstallKind = "site-project-runtime-install"
const runtimeInstallNotDispatched = "runtime_install_not_dispatched"

type ProjectRuntimeEvidence struct {
	RuntimeSHA256 string `json:"runtime_sha256"`
	TreeSHA256    string `json:"tree_sha256"`
}

func PlanNativeProjectRuntime(ctx context.Context, profile string) (OperationPlan, error) {
	intent, err := delivery.PlanProjectRuntimeInstall(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	raw, err := json.Marshal(intent)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: projectRuntimeInstallKind, Target: intent.Kind, Version: intent.Version, Action: "install",
		SHA256: intent.PlanSHA256, ArtifactSHA256: intent.ArchiveSHA, Manifest: string(raw)}, nil
}

func (p OperationPlan) runtimeInstallPlan() (delivery.ProjectRuntimeInstallPlan, bool) {
	if p.runtimeInstallBound() {
		preview, ok := p.runtimeInstallPreview()
		return preview.Intent, ok
	}
	var intent delivery.ProjectRuntimeInstallPlan
	if len(p.Manifest) > 2048 || json.Unmarshal([]byte(p.Manifest), &intent) != nil || !intent.Valid() ||
		intent.Kind != p.Target || intent.Version != p.Version || intent.PlanSHA256 != p.SHA256 || intent.ArchiveSHA != p.ArtifactSHA256 {
		return intent, false
	}
	raw, err := json.Marshal(intent)
	return intent, err == nil && string(raw) == p.Manifest
}

func (p OperationPlan) runtimeInstallBound() bool {
	return p.Kind == projectRuntimeInstallKind && p.Generation != ""
}

func runtimeInstallPreviewSHA(raw []byte) string {
	return digest(append([]byte("native-project-runtime-preflight-v1\x00"), raw...))
}

func (p OperationPlan) runtimeInstallPreview() (delivery.ProjectRuntimeInstallPreview, bool) {
	var preview delivery.ProjectRuntimeInstallPreview
	if !p.runtimeInstallBound() || len(p.Manifest) > 2048 {
		return preview, false
	}
	raw := []byte(p.Manifest)
	if json.Unmarshal(raw, &preview) != nil || !preview.Valid() || preview.Intent.Kind != p.Target ||
		preview.Intent.Version != p.Version || preview.Intent.ArchiveSHA != p.ArtifactSHA256 ||
		preview.Intent.PlanSHA256 != p.Generation || runtimeInstallPreviewSHA(raw) != p.SHA256 {
		return preview, false
	}
	canonical, err := json.Marshal(preview)
	return preview, err == nil && string(canonical) == p.Manifest
}

func (p OperationPlan) runtimeInstallTarget() (projectRuntimeTarget, bool) {
	preview, ok := p.runtimeInstallPreview()
	return projectRuntimeTarget{ProjectRuntimeInstallPlan: preview.Intent, Generation: p.Generation}, ok
}

func projectRuntimeInstallOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, *ProjectRuntimeEvidence, error) {
	intent, ok := op.Plan.runtimeInstallPlan()
	if !ok {
		return "", false, nil, operationError("runtime_plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return runtimeInstallNotDispatched, false, nil, nil
	}
	profile := siteProfile(cfg.ProjectRuntimes, op.Plan, func(p delivery.ProjectRuntimeInstallProfile) (string, string) {
		return p.Kind, p.Version
	})
	if profile == "" {
		return "", false, nil, operationError("runtime_profile", ErrMissing)
	}
	var receipt delivery.ProjectRuntimeInstallReceipt
	var dispatched bool
	var err error
	if preview, bound := op.Plan.runtimeInstallPreview(); bound {
		if execute && !cfg.ProjectRuntimeConsole {
			return "", false, nil, operationError("runtime_catalog", ErrConflict)
		}
		receipt, dispatched, err = delivery.ExecuteProjectRuntimeInstallFromPreview(ctx, profile, preview, execute, gate)
	} else {
		receipt, dispatched, err = delivery.ExecuteProjectRuntimeInstall(ctx, profile, intent.PlanSHA256, execute, gate)
	}
	if err != nil {
		return "", dispatched, nil, operationError("runtime_install", err)
	}
	if receipt.ProjectRuntimeInstallPlan != intent {
		return "", dispatched, nil, operationError("runtime_receipt", ErrConflict)
	}
	return "installed", dispatched, &ProjectRuntimeEvidence{RuntimeSHA256: receipt.RuntimeSHA256, TreeSHA256: receipt.TreeSHA256}, nil
}
