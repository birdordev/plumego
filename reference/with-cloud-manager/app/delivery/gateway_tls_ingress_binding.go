package delivery

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (b gatewayCertificateBinding) planTLSIngress(ctx context.Context, generation string) (_ GatewayCertificateIntent, retErr error) {
	root, err := b.gateway.profile.TLSIngress.openStateDirectory()
	if err != nil {
		return GatewayCertificateIntent{}, errTLSIngress
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	_, _, plan, err := b.prepareTLSIngress(ctx, root, generation)
	return plan, err
}

func (g *Gateway) checkTLSIngressBackend(ctx context.Context) (string, error) {
	if err := g.profile.TLSIngress.checkBackendSocket(); err != nil {
		return "", err
	}
	raw, etag, err := g.readCaddyApps(ctx)
	if err != nil {
		return "", err
	}
	var apps struct {
		HTTP caddyGatewayHTTP `json:"http"`
	}
	if json.Unmarshal(raw, &apps) != nil {
		return "", errTLSIngress
	}
	server, found := apps.HTTP.Servers[g.profile.Name]
	if !found || !server.AutoHTTPS.Disabled || len(server.Policies) != 0 || !server.TrustedUnix ||
		!slices.Equal(server.Listen, []string{g.profile.TLSIngress.listenBackend()}) ||
		len(server.ClientIP) != 0 && !slices.Equal(server.ClientIP, []string{"X-Forwarded-For"}) {
		return "", errTLSIngress
	}
	routes, err := json.Marshal(server.Routes)
	if err != nil || !bytes.Equal(routes, g.routes) {
		return "", errors.Join(errTLSIngress, err)
	}
	return etag, nil
}

func (b gatewayCertificateBinding) prepareTLSIngress(ctx context.Context, root *os.Root, generation string) (tlsIngressState, string, GatewayCertificateIntent, error) {
	g := b.gateway
	state, err := readTLSIngressState(root, g.profile.tlsIngressScope())
	if err != nil {
		return state, "", GatewayCertificateIntent{}, err
	}
	etag, err := g.checkTLSIngressBackend(ctx)
	if err != nil {
		return state, "", GatewayCertificateIntent{}, err
	}
	if err := b.site.checkOrigin(ctx); err != nil {
		return state, "", GatewayCertificateIntent{}, &OperationPhaseError{Phase: "site_health", Err: errors.Join(errTLSIngress, err)}
	}
	previous, exists := state.Sites[b.site.domain]
	visible := g.checkSite(ctx, b.site, 0).CertificateSHA256
	if ctx.Err() != nil || exists && !b.validTLSIngressPrevious(previous) ||
		visible != b.previousTLSIngressLeaf(previous) || !exists && len(state.Sites) >= maxTLSIngressCertificates {
		return state, "", GatewayCertificateIntent{}, errTLSIngress
	}
	baseline := sum([]byte(strings.Join([]string{"site-tls-ingress-binding-v1", etag, state.Revision,
		g.fingerprint("").ArtifactSHA256, b.dir}, "\x00")))
	plan, err := b.intent(baseline, previous.Bundle.LeafSHA, generation)
	return state, etag, plan, err
}

func (b gatewayCertificateBinding) validTLSIngressPrevious(previous ingressCertificate) bool {
	if time.Now().Before(previous.Bundle.ExpiresAt) {
		loaded, err := loadGatewayCertificate(previous.Directory, b.site.domain, b.gateway.ca)
		return err == nil && loaded == previous.Bundle
	}
	// 已到期的版本可以替换。旧文件仍须匹配基线，以便对账。
	chain, _, certificates, err := readGatewayCertificatePair(
		filepath.Join(previous.Directory, gatewayCertificateFile), filepath.Join(previous.Directory, gatewayPrivateKeyFile), b.site.domain)
	return err == nil && sum(chain) == previous.Bundle.ChainSHA && sum(certificates[0].Raw) == previous.Bundle.LeafSHA
}

func (b gatewayCertificateBinding) previousTLSIngressLeaf(previous ingressCertificate) string {
	if time.Now().Before(previous.Bundle.ExpiresAt) {
		return previous.Bundle.LeafSHA
	}
	return ""
}

func (b gatewayCertificateBinding) bindTLSIngress(ctx context.Context, path string, approved GatewayCertificateIntent,
	manifest GatewayCertificateManifest, execute bool, authorize func(context.Context) error,
) (_ string, _ bool, retErr error) {
	g := b.gateway
	if !execute {
		root, err := g.profile.TLSIngress.openStateDirectory()
		if err != nil {
			return "", false, errTLSIngress
		}
		defer func() { retErr = errors.Join(retErr, root.Close()) }()
		state, err := readTLSIngressState(root, g.profile.tlsIngressScope())
		if err != nil || state.Sites[b.site.domain] != (ingressCertificate{Directory: b.dir, Bundle: b.bundle}) {
			return "", false, errors.Join(errTLSIngress, err)
		}
		if _, err := g.checkTLSIngressBackend(ctx); err != nil || !b.active(ctx) {
			return "", false, errors.Join(errTLSIngress, err)
		}
		return "bound", false, nil
	}
	root, lock, err := lockDeliveryDirectory(ctx, g.profile.TLSIngress.StateDir, errTLSIngress)
	if err != nil {
		return "", false, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), root.Close()) }()
	before, etag, current, err := b.prepareTLSIngress(ctx, root, manifest.CatalogGeneration)
	if err != nil || current != approved || authorize == nil {
		return "", false, errors.Join(errTLSIngress, err)
	}
	if err := authorize(ctx); err != nil {
		return "", false, &OperationPhaseError{Phase: "authorization", Err: err}
	}
	if err := b.recheckTLSIngress(ctx, path, root, before, etag); err != nil {
		return "", false, &OperationPhaseError{Phase: "certificate_precondition", Err: err}
	}
	desired := tlsIngressState{Scope: before.Scope, Revision: rand.Text(), Sites: maps.Clone(before.Sites)}
	desired.Sites[b.site.domain] = ingressCertificate{Directory: b.dir, Bundle: b.bundle}
	wrote, writeErr := replaceTLSIngressState(root, desired)
	if !wrote {
		return "", false, &OperationPhaseError{Phase: "certificate_activation", Err: writeErr}
	}
	return b.settleTLSIngress(ctx, root, before, desired, etag, writeErr)
}

func (b gatewayCertificateBinding) recheckTLSIngress(ctx context.Context, path string, root *os.Root, before tlsIngressState, etag string) error {
	rechecked, err := loadGatewayCertificateBinding(path)
	if err != nil || rechecked.dir != b.dir || rechecked.bundle != b.bundle ||
		rechecked.gateway.fingerprint("").ArtifactSHA256 != b.gateway.fingerprint("").ArtifactSHA256 {
		return errors.Join(errTLSIngress, err)
	}
	if err := b.gateway.checkTLSIngressAuthority(root); err != nil {
		return err
	}
	state, err := readTLSIngressState(root, before.Scope)
	if err != nil || !sameTLSIngressState(before, state) {
		return errors.Join(errTLSIngress, err)
	}
	again, err := b.gateway.checkTLSIngressBackend(ctx)
	if err != nil || again != etag {
		return errors.Join(errTLSIngress, err)
	}
	return ctx.Err()
}

func (g *Gateway) checkTLSIngressAuthority(root *os.Root) error {
	opened, statErr := root.Stat(".")
	current, pathErr := os.Lstat(g.profile.TLSIngress.StateDir)
	if statErr != nil || pathErr != nil || !os.SameFile(opened, current) || current.Mode().Perm()&0077 != 0 {
		return errors.Join(errTLSIngress, statErr, pathErr)
	}
	_, trust, err := loadGatewayTrust(g.profile.RootCA)
	if err != nil || trust != g.caHash {
		return errors.Join(errTLSIngress, err)
	}
	return nil
}

func sameTLSIngressState(before, after tlsIngressState) bool {
	return before.Scope == after.Scope && before.Revision == after.Revision && maps.Equal(before.Sites, after.Sites)
}

func (b gatewayCertificateBinding) settleTLSIngress(ctx context.Context, root *os.Root, before, desired tlsIngressState, etag string, writeErr error) (string, bool, error) {
	verifyCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	verified := waitTLSIngress(verifyCtx, b.active)
	cancel()
	settleCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer stop()
	if err := b.gateway.checkTLSIngressAuthority(root); err != nil {
		return "", true, &OperationPhaseError{Phase: "certificate_reconciliation", Err: errors.Join(writeErr, err)}
	}
	state, err := readTLSIngressState(root, desired.Scope)
	if err != nil || !sameTLSIngressState(desired, state) {
		return "", true, &OperationPhaseError{Phase: "certificate_reconciliation", Err: errors.Join(errTLSIngress, writeErr, err)}
	}
	actualTag, routeErr := b.gateway.checkTLSIngressBackend(settleCtx)
	if verified && routeErr == nil && actualTag == etag && writeErr == nil {
		return "bound", true, nil
	}
	previous, exists := before.Sites[b.site.domain]
	if exists && !b.validTLSIngressPrevious(previous) {
		return "", true, &OperationPhaseError{Phase: "rollback", Err: errors.Join(errTLSIngress, writeErr, routeErr)}
	}
	before.Revision = rand.Text()
	restored, err := replaceTLSIngressState(root, before)
	if !restored || err != nil || !waitTLSIngress(settleCtx, func(ctx context.Context) bool {
		return b.oldCertificateVisible(ctx, b.previousTLSIngressLeaf(previous))
	}) {
		return "", true, &OperationPhaseError{Phase: "rollback", Err: errors.Join(errTLSIngress, writeErr, routeErr, err)}
	}
	return "rolled_back", true, &OperationPhaseError{Phase: "certificate_activation", Err: errors.Join(errTLSIngress, writeErr, routeErr)}
}

func waitTLSIngress(ctx context.Context, check func(context.Context) bool) bool {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		if check(ctx) && ctx.Err() == nil {
			return true
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	return false
}
