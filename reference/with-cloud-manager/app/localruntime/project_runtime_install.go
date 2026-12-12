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
	var intent delivery.ProjectRuntimeInstallPlan
	if len(p.Manifest) > 2048 || json.Unmarshal([]byte(p.Manifest), &intent) != nil || !intent.Valid() ||
		intent.Kind != p.Target || intent.Version != p.Version || intent.PlanSHA256 != p.SHA256 || intent.ArchiveSHA != p.ArtifactSHA256 {
		return intent, false
	}
	raw, err := json.Marshal(intent)
	return intent, err == nil && string(raw) == p.Manifest
}

func projectRuntimeInstallOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, *ProjectRuntimeEvidence) {
	intent, ok := op.Plan.runtimeInstallPlan()
	if !ok {
		return "", false, nil
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return runtimeInstallNotDispatched, false, nil
	}
	profile := siteProfile(cfg.ProjectRuntimes, op.Plan, func(p delivery.ProjectRuntimeInstallProfile) (string, string) {
		return p.Kind, p.Version
	})
	if profile == "" {
		return "", false, nil
	}
	receipt, dispatched, err := delivery.ExecuteProjectRuntimeInstall(ctx, profile, intent.PlanSHA256, execute, gate)
	if err != nil || receipt.ProjectRuntimeInstallPlan != intent {
		return "", dispatched, nil
	}
	return "installed", dispatched, &ProjectRuntimeEvidence{RuntimeSHA256: receipt.RuntimeSHA256, TreeSHA256: receipt.TreeSHA256}
}
