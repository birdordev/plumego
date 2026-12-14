package localruntime

import (
	"context"
	"database/sql"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const CertificatePreflightMigration = "0410_local_certificate_preflights"
const maxCertificateBindings = 24

type certificateTargets map[string]delivery.GatewayCertificateTarget

type certificateCatalogTarget interface {
	ConsoleKey() string
	Valid() bool
}

type certificatePreflightInput struct {
	ID         string `json:"id"`
	Profile    string `json:"profile"`
	Generation string `json:"generation"`
}

func certificatePreflights() connectorPreflights[certificateTargets, certificatePreflightInput] {
	return connectorPreflights[certificateTargets, certificatePreflightInput]{
		table: "cmp_local_certificate_preflights", catalog: "certificate_targets", events: "local_certificate_preflight_",
	}
}

func (targets certificateTargets) empty() bool { return len(targets) == 0 }

func (targets certificateTargets) valid() bool {
	return validCertificateTargets(targets)
}

func validCertificateTargets[T certificateCatalogTarget](targets map[string]T) bool {
	if targets == nil || len(targets) > maxCertificateBindings {
		return false
	}
	for key, target := range targets {
		if key != target.ConsoleKey() || !target.Valid() {
			return false
		}
	}
	return true
}

func (i certificatePreflightInput) preflightID() string { return i.ID }

func (i certificatePreflightInput) valid() bool {
	return workspaceJobID.MatchString(i.ID) && validSHA(i.Profile) && validSHA(i.Generation)
}

func (i certificatePreflightInput) matches(targets certificateTargets) bool {
	return targets[i.Profile].Generation == i.Generation
}

func (i certificatePreflightInput) matchesPlan(p OperationPlan) bool {
	m, ok := p.certificateCatalogPlan()
	return ok && p.valid() && certificatePlanTarget(p, m).ConsoleKey() == i.Profile && m.CatalogGeneration == i.Generation
}

func (i certificatePreflightInput) matchesCatalogPlan(targets certificateTargets, p OperationPlan) bool {
	m, ok := p.certificateCatalogPlan()
	return ok && m.CatalogGeneration == i.Generation && targets[i.Profile] == certificatePlanTarget(p, m)
}

func (p OperationPlan) certificateCatalogPlan() (delivery.GatewayCertificateManifest, bool) {
	if p.Kind != siteCertificateBindingKind || p.Action != "bind" {
		return delivery.GatewayCertificateManifest{}, false
	}
	m, err := delivery.ParseGatewayCertificateManifest(p.Manifest)
	return m, err == nil && m.CatalogGeneration != ""
}

func certificatePlanTarget(p OperationPlan, m delivery.GatewayCertificateManifest) delivery.GatewayCertificateTarget {
	return delivery.GatewayCertificateTarget{Gateway: p.Target, GatewayVersion: m.GatewayVersion, Generation: m.CatalogGeneration, TLSIngress: m.TLSIngress,
		GatewayCertificateBundle: delivery.GatewayCertificateBundle{Domain: m.Domain, Version: p.Version, ExpiresAt: m.ExpiresAt,
			LeafSHA: m.LeafSHA, ChainSHA: p.ArtifactSHA256, SelfSigned: m.SelfSigned}}
}

func checkCertificateCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, p OperationPlan, m delivery.GatewayCertificateManifest) error {
	targets, err := certificatePreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	target := certificatePlanTarget(p, m)
	if targets[target.ConsoleKey()] != target {
		return ErrConflict
	}
	return nil
}

func PruneCertificatePreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return certificatePreflights().prune(ctx, tx, tenant, project)
}

func (p OperationPlan) certificateCatalogBound() bool {
	if _, bound := p.certificateCatalogPlan(); bound {
		return true
	}
	if _, bound := p.acmeCatalogPlan(); bound {
		return true
	}
	_, bound := p.selfSignedCatalogPlan()
	return bound
}

func checkCertificateOperationCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	if manifest, bound := plan.certificateCatalogPlan(); bound {
		return checkCertificateCatalog(ctx, tx, scope, connector, plan, manifest)
	}
	if target, bound := plan.selfSignedCatalogPlan(); bound {
		return checkCertificateSelfSignedCatalog(ctx, tx, scope, connector, target)
	}
	if manifest, bound := plan.acmeCatalogPlan(); bound {
		return checkCertificateACMECatalog(ctx, tx, scope, connector, plan, manifest)
	}
	return nil
}
