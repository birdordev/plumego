package localruntime

import (
	"context"
	"errors"

	"with-cloud-manager/app/delivery"
)

const siteCertificateBindingKind = "site-certificate-bind"

func PlanSiteCertificateBinding(ctx context.Context, profile string) (OperationPlan, error) {
	intent, err := delivery.PlanGatewayCertificate(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	return siteCertificateBindingPlan(intent)
}

func siteCertificateBindingPlan(intent delivery.GatewayCertificateIntent) (OperationPlan, error) {
	m, err := delivery.ParseGatewayCertificateManifest(intent.Manifest)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: siteCertificateBindingKind, Action: "bind", Target: intent.Gateway, Version: intent.Version,
		Resource: m.Domain, SHA256: intent.SHA256, ArtifactSHA256: intent.ArtifactSHA256,
		BaselineSHA256: intent.BaselineSHA256, Manifest: intent.Manifest}, nil
}

func (p OperationPlan) validSiteCertificateBinding() bool {
	if !validLabel.MatchString(p.Version) || !validSHA(p.ArtifactSHA256) || !validSHA(p.BaselineSHA256) ||
		p.Generation != "" || p.Source != "" || p.Origin != "" || p.Size != 0 {
		return false
	}
	if p.Action == "generate" {
		return p.validSiteCertificateSelfSigned()
	}
	if p.Action == "automate" {
		return p.validSiteCertificateACME()
	}
	m, err := delivery.ParseGatewayCertificateManifest(p.Manifest)
	return err == nil && p.Action == "bind" && p.Resource == m.Domain &&
		p.SHA256 == delivery.GatewayCertificateFingerprint(p.Target, p.Version, p.ArtifactSHA256, p.BaselineSHA256, p.Manifest)
}

func siteCertificateBindingOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, error) {
	p := op.Plan
	if p.Kind != siteCertificateBindingKind || p.Action != "bind" || !p.valid() {
		return "", false, operationError("plan", ErrInvalid)
	}
	m, err := delivery.ParseGatewayCertificateManifest(p.Manifest)
	if err != nil {
		return "", false, operationError("plan", err)
	}
	var path string
	for _, candidate := range cfg.CertificateBindings {
		var binding delivery.GatewayCertificateBindingProfile
		if err := delivery.DecodeFile(candidate, &binding); err != nil {
			return "", false, operationError("profile", err)
		}
		if binding.Domain != p.Resource || binding.Version != p.Version {
			continue
		}
		var gateway delivery.GatewayProfile
		if err := delivery.DecodeFile(binding.Gateway, &gateway); err != nil {
			return "", false, operationError("profile", err)
		}
		if gateway.Name != p.Target || gateway.Version != m.GatewayVersion {
			continue
		}
		if path != "" {
			return "", false, operationError("profile", ErrConflict)
		}
		path = candidate
	}
	if path == "" {
		return "", false, operationError("profile", ErrMissing)
	}
	state, wrote, err := delivery.ExecuteGatewayCertificate(ctx, path, delivery.GatewayCertificateIntent{
		Gateway: p.Target, Version: p.Version, SHA256: p.SHA256, ArtifactSHA256: p.ArtifactSHA256,
		BaselineSHA256: p.BaselineSHA256, Manifest: p.Manifest,
	}, execute, gate)
	var phase *delivery.OperationPhaseError
	if err != nil && !errors.As(err, &phase) {
		err = operationError("certificate_binding", err)
	}
	return state, wrote, err
}
