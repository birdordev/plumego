package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const CertificateSelfSignedPreflightMigration = "0438_local_certificate_self_signed_preflights"
const certificateSelfSignedSegment = "certificate-self-signed"

type selfSignedCertificateTargets map[string]delivery.GatewaySelfSignedTarget

type selfSignedCertificatePreflightInput certificatePreflightInput

func certificateSelfSignedPreflights() connectorPreflights[selfSignedCertificateTargets, selfSignedCertificatePreflightInput] {
	return connectorPreflights[selfSignedCertificateTargets, selfSignedCertificatePreflightInput]{
		table: "cmp_local_certificate_self_signed_preflights", catalog: "certificate_self_signed_targets",
		events: "local_certificate_self_signed_preflight_",
	}
}

func (targets selfSignedCertificateTargets) empty() bool { return len(targets) == 0 }
func (targets selfSignedCertificateTargets) valid() bool { return validCertificateTargets(targets) }

func (i selfSignedCertificatePreflightInput) preflightID() string { return i.ID }
func (i selfSignedCertificatePreflightInput) valid() bool {
	return certificatePreflightInput(i).valid()
}

func (i selfSignedCertificatePreflightInput) matches(targets selfSignedCertificateTargets) bool {
	return targets[i.Profile].Generation == i.Generation
}

func (i selfSignedCertificatePreflightInput) matchesPlan(p OperationPlan) bool {
	target, ok := p.selfSignedCatalogPlan()
	return ok && p.valid() && target.ConsoleKey() == i.Profile && target.Generation == i.Generation
}

func (i selfSignedCertificatePreflightInput) matchesCatalogPlan(targets selfSignedCertificateTargets, p OperationPlan) bool {
	target, ok := p.selfSignedCatalogPlan()
	return ok && target.Generation == i.Generation && targets[i.Profile] == target
}

func (p OperationPlan) selfSignedCatalogPlan() (delivery.GatewaySelfSignedTarget, bool) {
	if p.Kind != siteCertificateBindingKind || p.Action != "generate" {
		return delivery.GatewaySelfSignedTarget{}, false
	}
	m, err := delivery.ParseGatewaySelfSignedManifest(p.Manifest)
	return delivery.GatewaySelfSignedTarget{Domain: m.Domain, Gateway: p.Target, GatewayVersion: m.GatewayVersion,
		Version: p.Version, Generation: m.CatalogGeneration, ValidDays: m.ValidDays}, err == nil && m.Domain == p.Resource
}

func (p OperationPlan) validSiteCertificateSelfSigned() bool {
	target, ok := p.selfSignedCatalogPlan()
	if !ok {
		return false
	}
	intent, err := target.Intent()
	return err == nil && certificateSelfSignedIntent(p) == intent
}

func certificateSelfSignedIntent(p OperationPlan) delivery.GatewayCertificateIntent {
	return delivery.GatewayCertificateIntent{Gateway: p.Target, Version: p.Version, SHA256: p.SHA256,
		ArtifactSHA256: p.ArtifactSHA256, BaselineSHA256: p.BaselineSHA256, Manifest: p.Manifest}
}

func checkCertificateSelfSignedCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, target delivery.GatewaySelfSignedTarget) error {
	targets, err := certificateSelfSignedPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[target.ConsoleKey()] != target {
		return ErrConflict
	}
	return nil
}

func PruneCertificateSelfSignedPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return certificateSelfSignedPreflights().prune(ctx, tx, tenant, project)
}

func (a agent) pollCertificateSelfSignedPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeCertificateProfiles(ctx, a.config.CertificateSelfSigned, delivery.DescribeGatewaySelfSignedTarget)
	return pollConnectorPreflight(a, ctx, token, certificateSelfSignedSegment, selfSignedCertificateTargets(targets), catalogErr,
		func(_ context.Context, work selfSignedCertificatePreflightInput) (*OperationPlan, error) {
			return prepareCertificateSelfSignedPreflight(work, paths[work.Profile])
		})
}

func prepareCertificateSelfSignedPreflight(work selfSignedCertificatePreflightInput, path string) (*OperationPlan, error) {
	if path == "" {
		return nil, ErrMissing
	}
	intent, err := delivery.PlanGatewaySelfSignedPreflight(path, work.Generation)
	if err != nil {
		return nil, err
	}
	m, err := delivery.ParseGatewaySelfSignedManifest(intent.Manifest)
	if err != nil {
		return nil, err
	}
	plan := OperationPlan{Kind: siteCertificateBindingKind, Action: "generate", Target: intent.Gateway,
		Version: intent.Version, Resource: m.Domain, SHA256: intent.SHA256, ArtifactSHA256: intent.ArtifactSHA256,
		BaselineSHA256: intent.BaselineSHA256, Manifest: intent.Manifest}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}

func siteCertificateSelfSignedOperation(ctx context.Context, cfg collectorConfig, journalScope string,
	op Operation, execute bool, gate operationGate,
) (string, bool, *delivery.GatewayCertificateBundle, error) {
	target, ok := op.Plan.selfSignedCatalogPlan()
	if !ok || !op.Plan.valid() || journalScope == "" || !validLabel.MatchString(op.ID) {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	targets, paths, err := describeCertificateProfiles(ctx, cfg.CertificateSelfSigned, delivery.DescribeGatewaySelfSignedTarget)
	if err != nil {
		return "", false, nil, operationError("profile", err)
	}
	key := target.ConsoleKey()
	if targets[key] != target {
		return "", false, nil, operationError("profile", ErrConflict)
	}
	bundle, wrote, runErr := delivery.ExecuteGatewaySelfSigned(ctx, paths[key], journalScope+"\x00"+op.ID,
		certificateSelfSignedIntent(op.Plan), execute, gate)
	if bundle.LeafSHA == "" {
		return "", wrote, nil, operationError("certificate_generation", runErr)
	}
	return "generated", wrote, &bundle, runErr
}

func (p OperationPlan) acceptsSelfSignedEvidence(bundle *delivery.GatewayCertificateBundle) bool {
	target, ok := p.selfSignedCatalogPlan()
	return ok && bundle.SelfSigned && bundle.Domain == target.Domain && bundle.Version == target.Version &&
		validSHA(bundle.LeafSHA) && validSHA(bundle.ChainSHA) && !bundle.ExpiresAt.IsZero()
}

func (p OperationPlan) freshSelfSignedEvidence(bundle *delivery.GatewayCertificateBundle, now time.Time) bool {
	target, ok := p.selfSignedCatalogPlan()
	return ok && bundle.ExpiresAt.After(now) && !bundle.ExpiresAt.After(now.Add(time.Duration(target.ValidDays)*24*time.Hour))
}
