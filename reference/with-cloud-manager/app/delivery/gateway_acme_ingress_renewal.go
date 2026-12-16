package delivery

import (
	"context"
	"errors"
)

// ReconcileGatewayACMEIngress 为已审批的 TLS 入口策略发布续期证书。
func ReconcileGatewayACMEIngress(ctx context.Context, path string) (bool, error) {
	var profile GatewayACMEProfile
	if err := DecodeFile(path, &profile); err != nil {
		return false, errGatewayACME
	}
	if profile.Ingress == nil {
		return false, nil
	}
	a, err := loadGatewayACMEProfile(profile)
	if err != nil {
		return false, err
	}
	if handled, changed, err := a.recoverRenewal(ctx); handled || err != nil {
		return changed, err
	}
	active, err := a.activeIngressRecord()
	if err != nil || active.ACME != a.ingress.enrollment {
		return false, err
	}
	candidate, err := a.ingressCandidate()
	if err != nil {
		return false, &OperationPhaseError{Phase: "acme_storage", Err: err}
	}
	defer clear(candidate.key)
	if candidate.record.Bundle.LeafSHA == active.Bundle.LeafSHA {
		return false, nil
	}
	if !candidate.record.Bundle.ExpiresAt.After(active.Bundle.ExpiresAt) {
		return false, &OperationPhaseError{Phase: "acme_renewal", Err: errGatewayACME}
	}
	cfg, err := a.readConfig(ctx)
	if err != nil || !cfg.installed {
		return false, errors.Join(errGatewayACME, err)
	}
	if err := a.site.checkOrigin(ctx); err != nil {
		return false, &OperationPhaseError{Phase: "site_health", Err: errors.Join(errGatewayACME, err)}
	}
	backend, err := a.gateway.checkTLSIngressBackend(ctx)
	if err != nil {
		return false, err
	}
	state, _, err := a.promoteIngressCandidate(ctx, candidate, active, backend, true)
	return state == "bound", err
}
