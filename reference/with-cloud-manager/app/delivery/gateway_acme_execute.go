package delivery

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"time"
)

const gatewayACMEWait = 60 * time.Second

func PlanGatewayACME(ctx context.Context, path string) (GatewayCertificateIntent, error) {
	a, err := loadGatewayACME(path)
	if err != nil {
		return GatewayCertificateIntent{}, err
	}
	_, _, intent, err := a.prepare(ctx)
	return intent, err
}

func (a gatewayACME) prepare(ctx context.Context) (gatewayACMEConfig, []byte, GatewayCertificateIntent, error) {
	cfg, err := a.readConfig(ctx)
	if err != nil || cfg.installed {
		return cfg, nil, GatewayCertificateIntent{}, errors.Join(errGatewayACME, err)
	}
	if _, err := CheckHealth(ctx, a.site.bundle); err != nil {
		return cfg, nil, GatewayCertificateIntent{}, &OperationPhaseError{Phase: "site_health", Err: errGatewayACME}
	}
	if status := a.gateway.checkSite(ctx, a.site, 0); status.CertificateSHA256 != "" || ctx.Err() != nil {
		return cfg, nil, GatewayCertificateIntent{}, errGatewayACME
	}
	desired, err := a.install(cfg)
	if err != nil {
		return cfg, nil, GatewayCertificateIntent{}, err
	}
	baseline := sum([]byte(cfg.etag))
	return cfg, desired, a.intent(baseline), nil
}

func (a gatewayACME) intent(baseline string) GatewayCertificateIntent {
	gateway, version := a.gateway.profile.Name, a.profile.Version
	return GatewayCertificateIntent{Gateway: gateway, Version: version, ArtifactSHA256: a.artifact, BaselineSHA256: baseline,
		Manifest: a.manifest, SHA256: GatewayACMEFingerprint(gateway, version, a.artifact, baseline, a.manifest)}
}

func ExecuteGatewayACME(ctx context.Context, path string, approved GatewayCertificateIntent, execute bool,
	authorize func(context.Context) error,
) (string, bool, *GatewayACMEEvidence, error) {
	a, err := loadGatewayACME(path)
	if err != nil || !hexDigestPattern.MatchString(approved.BaselineSHA256) || a.intent(approved.BaselineSHA256) != approved {
		return "", false, nil, errors.Join(errGatewayACME, err)
	}
	if !execute {
		cfg, err := a.readConfig(ctx)
		if err != nil || !cfg.installed {
			return "", false, nil, errors.Join(errGatewayACME, err)
		}
		if evidence := a.observe(ctx); evidence != nil {
			return "acme_managed", false, evidence, nil
		}
		return "", false, nil, errGatewayACME
	}
	cfg, desired, intent, err := a.prepare(ctx)
	if err != nil || approved != intent || authorize == nil {
		return "", false, nil, errors.Join(errGatewayACME, err)
	}
	if err := authorize(ctx); err != nil {
		return "", false, nil, &OperationPhaseError{Phase: "authorization", Err: err}
	}
	if current, err := loadGatewayACME(path); err != nil || current.intent(approved.BaselineSHA256) != approved {
		return "", false, nil, errors.Join(errGatewayACME, err)
	}
	_, _, writeErr := a.gateway.certificateRequest(ctx, http.MethodPatch, cfg.etag, desired)
	return a.verify(ctx, cfg, desired, writeErr)
}

func (a gatewayACME) observe(ctx context.Context) *GatewayACMEEvidence {
	status, leaf := a.gateway.probeSite(ctx, a.site, 0)
	if status.TLS != "valid" || status.ExpiresAt == nil || status.HTTPStatus < 200 || status.HTTPStatus >= 300 ||
		leaf == nil || len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != a.site.domain ||
		len(leaf.IPAddresses)+len(leaf.EmailAddresses)+len(leaf.URIs) != 0 || leaf.IsCA {
		return nil
	}
	return &GatewayACMEEvidence{LeafSHA: status.CertificateSHA256, ExpiresAt: *status.ExpiresAt}
}

func (a gatewayACME) verify(ctx context.Context, before gatewayACMEConfig, desired []byte, writeErr error) (string, bool, *GatewayACMEEvidence, error) {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	current, err := a.readConfig(readCtx)
	if err != nil {
		return "", true, nil, errors.Join(writeErr, err)
	}
	if bytes.Equal(current.body, before.body) && a.gateway.checkSite(readCtx, a.site, 0).CertificateSHA256 == "" && readCtx.Err() == nil {
		return "rolled_back", true, nil, errors.Join(errGatewayACME, writeErr)
	}
	if !current.installed || !bytes.Equal(current.body, desired) {
		return "", true, nil, errors.Join(errGatewayACME, writeErr)
	}
	waitCtx, stopWaiting := context.WithTimeout(ctx, gatewayACMEWait)
	evidence := a.waitForCertificate(waitCtx)
	stopWaiting()
	settleCtx, stopSettling := context.WithTimeout(context.WithoutCancel(ctx), 24*time.Second)
	defer stopSettling()
	current, err = a.readConfig(settleCtx)
	if err != nil || !bytes.Equal(current.body, desired) || !current.installed {
		return "", true, nil, errors.Join(errGatewayACME, writeErr, err)
	}
	if evidence != nil {
		return "acme_managed", true, evidence, writeErr
	}
	return a.restore(settleCtx, before.body, current.etag, writeErr)
}

func (a gatewayACME) waitForCertificate(ctx context.Context) *GatewayACMEEvidence {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if result := a.observe(ctx); result != nil {
			return result
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (a gatewayACME) restore(ctx context.Context, backup []byte, etag string, writeErr error) (string, bool, *GatewayACMEEvidence, error) {
	_, _, restoreErr := a.gateway.certificateRequest(ctx, http.MethodPatch, etag, backup)
	current, err := a.readConfig(ctx)
	if err != nil || current.installed || !bytes.Equal(current.body, backup) ||
		a.gateway.checkSite(ctx, a.site, 0).CertificateSHA256 != "" || ctx.Err() != nil {
		return "", true, nil, &OperationPhaseError{Phase: "acme_rollback", Err: errors.Join(errGatewayACME, writeErr, restoreErr, err)}
	}
	return "rolled_back", true, nil, &OperationPhaseError{Phase: "acme_validation", Err: errors.Join(errGatewayACME, writeErr, restoreErr)}
}
