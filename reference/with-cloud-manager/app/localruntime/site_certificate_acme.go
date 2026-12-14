package localruntime

import (
	"context"
	"errors"

	"with-cloud-manager/app/delivery"
)

func PlanSiteCertificateACME(ctx context.Context, profile string) (OperationPlan, error) {
	intent, err := delivery.PlanGatewayACME(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	return siteCertificateACMEPlan(intent)
}

func siteCertificateACMEPlan(intent delivery.GatewayCertificateIntent) (OperationPlan, error) {
	m, err := delivery.ParseGatewayACMEManifest(intent.Manifest)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: siteCertificateBindingKind, Action: "automate", Target: intent.Gateway,
		Version: intent.Version, Resource: m.Domain, SHA256: intent.SHA256, ArtifactSHA256: intent.ArtifactSHA256,
		BaselineSHA256: intent.BaselineSHA256, Manifest: intent.Manifest}, nil
}

func (p OperationPlan) validSiteCertificateACME() bool {
	m, err := delivery.ParseGatewayACMEManifest(p.Manifest)
	return err == nil && m.Domain == p.Resource && m.PreviousAccountVersion != p.Version &&
		(m.CatalogGeneration == "" || acmePlanTarget(p, m).Valid()) &&
		delivery.GatewayACMEFingerprint(p.Target, p.Version, p.ArtifactSHA256, p.BaselineSHA256, p.Manifest) == p.SHA256
}

func siteCertificateACMEOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, *delivery.GatewayACMEEvidence, error) {
	p := op.Plan
	if p.Kind != siteCertificateBindingKind || p.Action != "automate" || !p.valid() {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	m, err := delivery.ParseGatewayACMEManifest(p.Manifest)
	if err != nil {
		return "", false, nil, operationError("plan", err)
	}
	path, err := findCertificateACMEProfile(cfg.CertificateAutomation, p, m.GatewayVersion)
	if err != nil {
		return "", false, nil, operationError("profile", err)
	}
	state, wrote, evidence, err := delivery.ExecuteGatewayACME(ctx, path, delivery.GatewayCertificateIntent{
		Gateway: p.Target, Version: p.Version, SHA256: p.SHA256, ArtifactSHA256: p.ArtifactSHA256,
		BaselineSHA256: p.BaselineSHA256, Manifest: p.Manifest,
	}, execute, gate)
	var phase *delivery.OperationPhaseError
	if err != nil && !errors.As(err, &phase) {
		err = operationError("acme", err)
	}
	return state, wrote, evidence, err
}

func findCertificateACMEProfile(profiles []string, p OperationPlan, gatewayVersion string) (string, error) {
	var path string
	for _, candidate := range profiles {
		var profile delivery.GatewayACMEProfile
		if err := delivery.DecodeFile(candidate, &profile); err != nil {
			return "", err
		}
		if profile.Domain != p.Resource || profile.Version != p.Version {
			continue
		}
		var gateway delivery.GatewayProfile
		if err := delivery.DecodeFile(profile.Gateway, &gateway); err != nil {
			return "", err
		}
		if gateway.Name != p.Target || gateway.Version != gatewayVersion {
			continue
		}
		if path != "" {
			return "", ErrConflict
		}
		path = candidate
	}
	if path == "" {
		return "", ErrMissing
	}
	return path, nil
}
