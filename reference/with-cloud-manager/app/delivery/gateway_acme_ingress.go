package delivery

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"time"
)

type acmeIngressPreflight struct {
	config   gatewayACMEConfig
	detached []byte
	desired  []byte
	previous ingressCertificate
	backend  string
	intent   GatewayCertificateIntent
}

func (a gatewayACME) prepareIngress(ctx context.Context, generation string) (result acmeIngressPreflight, retErr error) {
	if generation != "" && generation != acmeCatalogGeneration(a.artifact) {
		return result, errGatewayACME
	}
	cfg, err := a.readConfig(ctx)
	if err != nil {
		return result, err
	}
	root, err := a.gateway.profile.TLSIngress.openStateDirectory()
	if err != nil {
		return result, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	state, err := readTLSIngressState(root, a.gateway.profile.tlsIngressScope())
	if err != nil {
		return result, err
	}
	previous, exists := state.Sites[a.site.domain]
	if a.rotation != nil && (!exists || previous.ACME != a.rotation.previousEnrollment || cfg.predecessor < 0 || cfg.installed) {
		return result, errGatewayACME
	}
	if cfg.installed && previous.ACME == a.ingress.enrollment || !exists && len(state.Sites) >= maxTLSIngressCertificates {
		return result, errGatewayACME
	}
	backend, err := a.gateway.checkTLSIngressBackend(ctx)
	if err != nil {
		return result, err
	}
	b := gatewayCertificateBinding{gateway: a.gateway, site: a.site}
	if exists && !b.validTLSIngressPrevious(previous) || !b.oldCertificateVisible(ctx, b.previousTLSIngressLeaf(previous)) {
		return result, errGatewayACME
	}
	if err := a.site.checkOrigin(ctx); err != nil {
		return result, &OperationPhaseError{Phase: "site_health", Err: errors.Join(errGatewayACME, err)}
	}
	desired := cfg.body
	if !cfg.installed {
		desired, err = a.install(cfg)
		if err != nil {
			return result, err
		}
	}
	var detached []byte
	if a.rotation != nil {
		detached, err = a.detachPreviousIssuer(cfg)
		if err != nil {
			return result, err
		}
	}
	target, err := json.Marshal(previous)
	if err != nil {
		return result, err
	}
	baseline := sum([]byte(strings.Join([]string{"site-ingress-acme-v1", cfg.etag, backend, sum(target)}, "\x00")))
	intent, err := a.intent(baseline, generation)
	return acmeIngressPreflight{config: cfg, detached: detached, desired: desired, previous: previous, backend: backend, intent: intent}, err
}

func (a gatewayACME) executeIngress(ctx context.Context, path string, approved GatewayCertificateIntent, generation string,
	execute bool, authorize func(context.Context) error,
) (string, bool, *GatewayACMEEvidence, error) {
	if !execute {
		return a.observeIngress(ctx)
	}
	before, err := a.prepareIngress(ctx, generation)
	if err != nil || before.intent != approved || authorize == nil {
		return "", false, nil, errors.Join(errGatewayACME, err)
	}
	if err := authorize(ctx); err != nil {
		return "", false, nil, &OperationPhaseError{Phase: "authorization", Err: err}
	}
	current, err := loadGatewayACME(path)
	if err != nil || !current.matches(approved, generation) {
		return "", false, nil, errors.Join(errGatewayACME, err)
	}
	confirmed, err := current.prepareIngress(ctx, generation)
	if err != nil || confirmed.intent != approved {
		return "", false, nil, errors.Join(errGatewayACME, err)
	}
	a = current
	before = confirmed
	if err := a.ingress.prepareStorage(); err != nil {
		return "", false, nil, &OperationPhaseError{Phase: "acme_storage", Err: err}
	}
	issuerChanged := !before.config.installed
	var issuerErr error
	etag := before.config.etag
	if a.rotation != nil {
		// 先将该域名退出专用签发进程的缓存，流量入口继续使用当前证书。
		_, _, detachErr := a.issuerGateway().certificateRequest(ctx, http.MethodPatch, etag, before.detached)
		checkCtx, stopChecking := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		detached, err := a.readConfig(checkCtx)
		stopChecking()
		if err != nil || !bytes.Equal(detached.body, before.detached) {
			if err == nil && bytes.Equal(detached.body, before.config.body) {
				return "rolled_back", true, nil, errors.Join(errGatewayACME, detachErr)
			}
			return "", true, nil, errors.Join(errGatewayACME, detachErr, err)
		}
		etag, issuerErr = detached.etag, detachErr
	}
	if issuerChanged {
		_, _, writeErr := a.issuerGateway().certificateRequest(ctx, http.MethodPatch, etag, before.desired)
		issuerErr = errors.Join(issuerErr, writeErr)
	}
	checkCtx, stopChecking := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	cfg, err := a.readConfig(checkCtx)
	stopChecking()
	if err != nil || !cfg.installed || !bytes.Equal(cfg.body, before.desired) {
		if err == nil && a.rotation != nil && bytes.Equal(cfg.body, before.detached) {
			return a.restoreIngressIssuer(ctx, before, before.detached, issuerErr)
		}
		if err == nil && issuerChanged && bytes.Equal(cfg.body, before.config.body) {
			return "rolled_back", true, nil, errors.Join(errGatewayACME, issuerErr)
		}
		return "", issuerChanged, nil, errors.Join(errGatewayACME, issuerErr, err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, a.certificateWait())
	candidate, err := a.waitIngressCandidate(waitCtx)
	cancel()
	var state string
	var dispatched bool
	if err == nil {
		defer clear(candidate.key)
		if a.rotation != nil && candidate.record.Bundle.LeafSHA == before.previous.Bundle.LeafSHA {
			return a.restoreIngressIssuer(ctx, before, before.desired, errors.Join(issuerErr, errGatewayACME))
		}
		rechecked, profileErr := loadGatewayACME(path)
		if profileErr != nil || !rechecked.matches(approved, generation) {
			err = &OperationPhaseError{Phase: "acme_precondition", Err: errors.Join(errGatewayACME, profileErr)}
		} else {
			state, dispatched, err = a.promoteIngressCandidate(ctx, candidate, before.previous, before.backend, false)
		}
		if err == nil && state == "bound" {
			b := candidate.record.Bundle
			return "acme_managed", true, &GatewayACMEEvidence{LeafSHA: b.LeafSHA, ExpiresAt: b.ExpiresAt}, issuerErr
		}
		if dispatched && state != "rolled_back" {
			return "", true, nil, errors.Join(issuerErr, err)
		}
	}
	if issuerChanged {
		return a.restoreIngressIssuer(ctx, before, before.desired, errors.Join(issuerErr, err))
	}
	return state, dispatched, nil, errors.Join(errGatewayACME, err)
}

func (a gatewayACME) observeIngress(ctx context.Context) (string, bool, *GatewayACMEEvidence, error) {
	cfg, err := a.readConfig(ctx)
	if err != nil || !cfg.installed {
		return "", false, nil, errors.Join(errGatewayACME, err)
	}
	record, err := a.activeIngressRecord()
	if err != nil || record.ACME != a.ingress.enrollment {
		return "", false, nil, errors.Join(errGatewayACME, err)
	}
	if _, err := a.gateway.checkTLSIngressBackend(ctx); err != nil {
		return "", false, nil, err
	}
	evidence := a.observe(ctx)
	if evidence == nil || evidence.LeafSHA != record.Bundle.LeafSHA || !evidence.ExpiresAt.Equal(record.Bundle.ExpiresAt) {
		return "", false, nil, errGatewayACME
	}
	return "acme_managed", false, evidence, nil
}

func (a gatewayACME) activeIngressRecord() (_ ingressCertificate, retErr error) {
	root, err := a.gateway.profile.TLSIngress.openStateDirectory()
	if err != nil {
		return ingressCertificate{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	state, err := readTLSIngressState(root, a.gateway.profile.tlsIngressScope())
	return state.Sites[a.site.domain], err
}

func (a gatewayACME) waitIngressCandidate(ctx context.Context) (ingressACMECandidate, error) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var last error
	for ctx.Err() == nil {
		candidate, err := a.ingressCandidate()
		if err == nil {
			return candidate, nil
		}
		last = err
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	return ingressACMECandidate{}, &OperationPhaseError{Phase: "acme_issuance", Err: errors.Join(errGatewayACME, last, ctx.Err())}
}

func (a gatewayACME) restoreIngressIssuer(ctx context.Context, before acmeIngressPreflight, expected []byte, cause error) (string, bool, *GatewayACMEEvidence, error) {
	settleCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer stop()
	current, err := a.readConfig(settleCtx)
	if err != nil || !bytes.Equal(current.body, expected) {
		return "", true, nil, &OperationPhaseError{Phase: "acme_rollback", Err: errors.Join(errGatewayACME, cause, err)}
	}
	if a.rotation != nil && current.installed {
		// 失败的签发任务也可能已经把候选证书载入缓存，回退前退出同一个域名。
		_, _, writeErr := a.issuerGateway().certificateRequest(settleCtx, http.MethodPatch, current.etag, before.detached)
		current, err = a.readConfig(settleCtx)
		if err != nil || !bytes.Equal(current.body, before.detached) {
			return "", true, nil, &OperationPhaseError{Phase: "acme_rollback", Err: errors.Join(errGatewayACME, cause, writeErr, err)}
		}
		cause = errors.Join(cause, writeErr)
	}
	_, _, writeErr := a.issuerGateway().certificateRequest(settleCtx, http.MethodPatch, current.etag, before.config.body)
	observed, err := a.readConfig(settleCtx)
	if err != nil || observed.installed || !bytes.Equal(observed.body, before.config.body) {
		return "", true, nil, &OperationPhaseError{Phase: "acme_rollback", Err: errors.Join(errGatewayACME, cause, writeErr, err)}
	}
	return "rolled_back", true, nil, &OperationPhaseError{Phase: "acme_validation", Err: errors.Join(errGatewayACME, cause, writeErr)}
}

func (a gatewayACME) promoteIngressCandidate(ctx context.Context, candidate ingressACMECandidate, expected ingressCertificate,
	backend string, renewal bool,
) (_ string, _ bool, retErr error) {
	g := a.gateway
	root, lock, err := lockDeliveryDirectory(ctx, g.profile.TLSIngress.StateDir, errTLSIngress)
	if err != nil {
		return "", false, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), root.Close()) }()
	state, err := readTLSIngressState(root, g.profile.tlsIngressScope())
	if err != nil || state.Sites[a.site.domain] != expected {
		return "", false, errors.Join(errTLSIngress, err)
	}
	currentBackend, err := g.checkTLSIngressBackend(ctx)
	if err != nil || currentBackend != backend {
		return "", false, errors.Join(errTLSIngress, err)
	}
	cfg, err := a.readConfig(ctx)
	if err != nil || !cfg.installed {
		return "", false, errors.Join(errGatewayACME, err)
	}
	b := gatewayCertificateBinding{gateway: g, site: a.site, bundle: candidate.record.Bundle, dir: candidate.record.Directory}
	if err := g.checkTLSIngressAuthority(root); err != nil {
		return "", false, err
	}
	if expected.Directory != "" && !b.validTLSIngressPrevious(expected) || !b.oldCertificateVisible(ctx, b.previousTLSIngressLeaf(expected)) {
		return "", false, errTLSIngress
	}
	if err := a.publishIngressCandidate(candidate); err != nil {
		return "", false, &OperationPhaseError{Phase: "acme_storage", Err: err}
	}
	desired := tlsIngressState{Scope: state.Scope, Revision: rand.Text(), Sites: maps.Clone(state.Sites)}
	desired.Sites[a.site.domain] = candidate.record
	if len(desired.Sites) > maxTLSIngressCertificates || ctx.Err() != nil {
		return "", false, errors.Join(errTLSIngress, ctx.Err())
	}
	if renewal {
		if err := a.stageRenewal(root, state.Scope, expected, candidate.record, backend); err != nil {
			return "", false, &OperationPhaseError{Phase: "certificate_checkpoint", Err: err}
		}
	}
	wrote, err := replaceTLSIngressState(root, desired)
	if !wrote {
		return "", false, &OperationPhaseError{Phase: "certificate_activation", Err: err}
	}
	outcome, dispatched, err := b.settleTLSIngress(ctx, root, state, desired, backend, err)
	if renewal && (outcome == "bound" || outcome == "rolled_back") {
		err = errors.Join(err, a.finishRenewal(root))
	}
	return outcome, dispatched, err
}
