package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type acmeRenewalCheckpoint struct {
	Scope     string             `json:"scope"`
	Previous  ingressCertificate `json:"previous"`
	Candidate ingressCertificate `json:"candidate"`
	Backend   string             `json:"backend_revision"`
}

func (p acmeRenewalCheckpoint) valid(domain, scope string) bool {
	return p.Scope == scope && p.Previous.valid(domain) && p.Candidate.valid(domain) &&
		p.Previous.ACME != "" && p.Previous.ACME == p.Candidate.ACME &&
		p.Candidate.Bundle.LeafSHA != p.Previous.Bundle.LeafSHA &&
		p.Candidate.Bundle.ExpiresAt.After(p.Previous.Bundle.ExpiresAt) &&
		p.Backend != "" && len(p.Backend) <= 1024 && !strings.ContainsAny(p.Backend, "\x00\r\n")
}

func (a gatewayACME) renewalCheckpointName() string {
	return ".ingress-acme-renewal-" + sum([]byte(a.site.domain))
}

func (a gatewayACME) stageRenewal(root *os.Root, scope string, previous, candidate ingressCertificate, backend string) error {
	pending := acmeRenewalCheckpoint{Scope: scope, Previous: previous, Candidate: candidate, Backend: backend}
	if !pending.valid(a.site.domain, scope) {
		return errTLSIngress
	}
	raw, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	// The previous certificate must be durable before the serving state can be replaced.
	return publishSiteContent(root, a.renewalCheckpointName(), raw)
}

func (a gatewayACME) finishRenewal(root *os.Root) error {
	if err := root.Remove(a.renewalCheckpointName()); err != nil {
		return err
	}
	return syncWorkspaceFolder(root)
}

func (a gatewayACME) recoverRenewal(ctx context.Context) (_ bool, _ bool, retErr error) {
	g := a.gateway
	name := a.renewalCheckpointName()
	info, err := os.Lstat(filepath.Join(g.profile.TLSIngress.StateDir, name))
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<10 {
		return true, false, errors.Join(errTLSIngress, err)
	}
	root, lock, err := lockDeliveryDirectory(ctx, g.profile.TLSIngress.StateDir, errTLSIngress)
	if err != nil {
		return true, false, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), root.Close()) }()
	raw, err := readSiteDestination(root, name)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	scope := g.profile.tlsIngressScope()
	var pending acmeRenewalCheckpoint
	if err != nil || len(raw) > 8<<10 || decodeSiteJSON(raw, &pending) != nil || !pending.valid(a.site.domain, scope) {
		return true, false, errors.Join(errTLSIngress, err)
	}
	state, err := readTLSIngressState(root, scope)
	if err != nil {
		return true, false, err
	}
	if err := g.checkTLSIngressAuthority(root); err != nil {
		return true, false, err
	}
	active := state.Sites[a.site.domain]
	if active != pending.Candidate && active != pending.Previous {
		// A newer binding owns the slot. Drop the obsolete checkpoint without touching its certificate.
		return false, false, a.finishRenewal(root)
	}
	if pending.Candidate.ACME != a.ingress.enrollment {
		return true, false, nil
	}
	b := gatewayCertificateBinding{gateway: g, site: a.site, bundle: pending.Candidate.Bundle, dir: pending.Candidate.Directory}
	if active == pending.Previous {
		verify, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if !b.validTLSIngressPrevious(pending.Previous) || !waitTLSIngress(verify, func(ctx context.Context) bool {
			return b.oldCertificateVisible(ctx, b.previousTLSIngressLeaf(pending.Previous))
		}) {
			return true, false, &OperationPhaseError{Phase: "certificate_reconciliation", Err: errors.Join(errTLSIngress, verify.Err())}
		}
		return true, false, a.finishRenewal(root)
	}
	cfg, policyErr := a.readConfig(ctx)
	if !cfg.installed {
		policyErr = errors.Join(errGatewayACME, policyErr)
	}
	before := tlsIngressState{Scope: scope, Sites: maps.Clone(state.Sites)}
	before.Sites[a.site.domain] = pending.Previous
	outcome, _, err := b.settleTLSIngress(ctx, root, before, state, pending.Backend, policyErr)
	if outcome == "bound" || outcome == "rolled_back" {
		err = errors.Join(err, a.finishRenewal(root))
	}
	return true, outcome == "bound", err
}
