package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const CertificateACMEPreflightMigration = "0411_local_certificate_acme_preflights"
const certificateACMESegment = "certificate-acme"

type acmeCertificateTargets map[string]delivery.GatewayACMETarget

type acmeCertificatePreflightInput certificatePreflightInput

func certificateACMEPreflights() connectorPreflights[acmeCertificateTargets, acmeCertificatePreflightInput] {
	return connectorPreflights[acmeCertificateTargets, acmeCertificatePreflightInput]{
		table: "cmp_local_certificate_acme_preflights", catalog: "certificate_acme_targets", events: "local_certificate_acme_preflight_",
	}
}

func (targets acmeCertificateTargets) empty() bool { return len(targets) == 0 }
func (targets acmeCertificateTargets) valid() bool { return validCertificateTargets(targets) }

func (i acmeCertificatePreflightInput) preflightID() string { return i.ID }
func (i acmeCertificatePreflightInput) valid() bool         { return certificatePreflightInput(i).valid() }

func (i acmeCertificatePreflightInput) matches(targets acmeCertificateTargets) bool {
	return targets[i.Profile].Generation == i.Generation
}

func (i acmeCertificatePreflightInput) matchesPlan(p OperationPlan) bool {
	m, ok := p.acmeCatalogPlan()
	return ok && p.valid() && acmePlanTarget(p, m).ConsoleKey() == i.Profile && m.CatalogGeneration == i.Generation
}

func (i acmeCertificatePreflightInput) matchesCatalogPlan(targets acmeCertificateTargets, p OperationPlan) bool {
	m, ok := p.acmeCatalogPlan()
	return ok && m.CatalogGeneration == i.Generation && targets[i.Profile] == acmePlanTarget(p, m)
}

func (p OperationPlan) acmeCatalogPlan() (delivery.GatewayACMEManifest, bool) {
	if p.Kind != siteCertificateBindingKind || p.Action != "automate" {
		return delivery.GatewayACMEManifest{}, false
	}
	m, err := delivery.ParseGatewayACMEManifest(p.Manifest)
	return m, err == nil && m.CatalogGeneration != ""
}

func acmePlanTarget(p OperationPlan, m delivery.GatewayACMEManifest) delivery.GatewayACMETarget {
	return delivery.GatewayACMETarget{Domain: m.Domain, Gateway: p.Target, GatewayVersion: m.GatewayVersion, Version: p.Version,
		IssuerOrigin: m.IssuerOrigin, Challenge: m.Challenge, DNSProvider: m.DNSProvider, TLSIngress: m.TLSIngress,
		ArtifactSHA256: p.ArtifactSHA256, Generation: m.CatalogGeneration, PreviousAccountVersion: m.PreviousAccountVersion}
}

func checkCertificateACMECatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, p OperationPlan, m delivery.GatewayACMEManifest) error {
	targets, err := certificateACMEPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	target := acmePlanTarget(p, m)
	if targets[target.ConsoleKey()] != target {
		return ErrConflict
	}
	return nil
}

func PruneCertificateACMEPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return certificateACMEPreflights().prune(ctx, tx, tenant, project)
}

func (a agent) pollCertificateACMEPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeCertificateProfiles(ctx, a.config.CertificateAutomation, delivery.DescribeGatewayACMETarget)
	return pollConnectorPreflight(a, ctx, token, certificateACMESegment, acmeCertificateTargets(targets), catalogErr,
		func(ctx context.Context, work acmeCertificatePreflightInput) (*OperationPlan, error) {
			ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
			defer cancel()
			return prepareCertificateACMEPreflight(ctx, work, paths[work.Profile])
		})
}

func prepareCertificateACMEPreflight(ctx context.Context, work acmeCertificatePreflightInput, path string) (*OperationPlan, error) {
	if path == "" {
		return nil, ErrMissing
	}
	intent, err := delivery.PlanGatewayACMEPreflight(ctx, path, work.Generation)
	if err != nil {
		return nil, err
	}
	plan, err := siteCertificateACMEPlan(intent)
	if err != nil {
		return nil, err
	}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
