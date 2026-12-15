package delivery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"
)

func (g *Gateway) loadNativeRetirement(bundle *NativeLNMPReleaseBundle) error {
	origin, err := loadGatewaySite(SiteBinding{NativeLNMP: bundle})
	if err != nil {
		return err
	}
	for _, kept := range g.sites {
		if kept.name() == origin.name() || origin.conflicts(kept) {
			return errGatewayRetirement
		}
		if kept.native != nil && !disjointSnapshotLocations(kept.native.site.MySQLData, origin.native.site.MySQLData) {
			return errGatewayRetirement
		}
	}
	g.retiringHost, err = ServiceHostIdentity()
	if err != nil {
		return err
	}
	g.retiringNative = origin.native
	return nil
}

func (g *Gateway) planNativeRetirement(ctx context.Context) (_ GatewayIntent, retErr error) {
	if !g.profile.Retirement.ProtectUntil.After(time.Now()) {
		return GatewayIntent{}, errGatewayRetirement
	}
	repo, point, err := g.lockRetirement(ctx)
	if err != nil {
		return GatewayIntent{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	units, lock, err := openLNMPSystemUnits(ctx)
	if err != nil {
		return GatewayIntent{}, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), units.Close()) }()
	release, err := g.retiringNative.bundle.load(ctx)
	if err != nil {
		return GatewayIntent{}, err
	}
	invocations, err := release.retirementState(ctx, units, point.Database.Manifest.EngineID)
	if err != nil {
		return GatewayIntent{}, err
	}
	current, etag, err := g.current(ctx)
	if err != nil {
		return GatewayIntent{}, err
	}
	if bytes.Equal(current, g.routes) {
		protect, err := repo.recoveryProtection(point.ID, g.profile.Retirement.RecoverySHA256)
		if err != nil || protect.IsZero() {
			return GatewayIntent{}, errors.Join(errGatewayRetirement, err)
		}
		if _, err := nativeRetirementRemaining(invocations, invocations); err != nil {
			return GatewayIntent{}, err
		}
		for i, invocation := range invocations {
			if invocation == "" {
				invocations[i] = sum([]byte("native-lnmp-retirement-inactive\x00" + release.units[i]))
			}
		}
	} else {
		if slices.Contains(invocations, "") || !g.allowsLifecycle(current) {
			return GatewayIntent{}, errGatewayRetirement
		}
		if err := release.verifyActive(ctx, units); err != nil {
			return GatewayIntent{}, err
		}
	}
	if _, err := g.verifyNativeOrigins(ctx, units); err != nil {
		return GatewayIntent{}, err
	}
	treeSHA, err := g.nativeReclaimTreeSHA(release.site)
	if err != nil {
		return GatewayIntent{}, err
	}
	if treeSHA != "" {
		root, err := repo.openNativeReclaims()
		if err != nil {
			return GatewayIntent{}, err
		}
		if err := root.Close(); err != nil {
			return GatewayIntent{}, err
		}
	}
	bound := *g
	bound.retirementManifest, err = g.describeRetirement(invocations, treeSHA)
	if err != nil {
		return GatewayIntent{}, err
	}
	return bound.fingerprint(sum([]byte(etag))), nil
}

func (g *Gateway) executeNativeRetirement(ctx context.Context, approved GatewayIntent, execute bool,
	authorize func(context.Context) error,
) (_ bool, _ bool, retErr error) {
	manifest, err := ParseGatewayRetirementManifest(approved.Manifest)
	if err != nil || len(manifest.NativeInvocations) != 3 {
		return false, false, errors.Join(errGatewayRetirement, err)
	}
	bound := *g
	bound.retirementManifest, err = g.describeRetirement(manifest.NativeInvocations, manifest.ReclaimTreeSHA)
	if err != nil || bound.fingerprint(approved.BaselineSHA256) != approved {
		return false, false, errors.Join(errGatewayRetirement, err)
	}
	repo, point, err := g.lockRetirement(ctx)
	if err != nil {
		return false, false, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	units, lock, err := openLNMPSystemUnits(ctx)
	if err != nil {
		return false, false, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), units.Close()) }()
	release, err := g.retiringNative.bundle.load(ctx)
	if err != nil {
		return false, false, err
	}
	treeSHA, err := g.nativeReclaimTreeSHA(release.site)
	if err != nil || treeSHA != manifest.ReclaimTreeSHA {
		return false, false, errors.Join(errNativeReclaim, err)
	}
	return bound.stopNativeRetirement(ctx, repo, units, release, point.Database.Manifest.EngineID, approved, manifest, execute, authorize)
}

func (g *Gateway) stopNativeRetirement(ctx context.Context, repo *snapshotRepository, units *os.Root, release nativeLNMPRelease,
	uuid string, approved GatewayIntent, manifest GatewayRetirementManifest, execute bool, authorize func(context.Context) error,
) (bool, bool, error) {
	checkState := func(ctx context.Context) (int, error) {
		invocations, err := release.retirementState(ctx, units, uuid)
		if err != nil {
			return 0, err
		}
		return nativeRetirementRemaining(invocations, manifest.NativeInvocations)
	}
	allow := func(ctx context.Context) error {
		if authorize == nil || !manifest.ProtectUntil.After(time.Now()) {
			return &OperationPhaseError{Phase: "authorization", Err: errGatewayRetirement}
		}
		if err := authorize(ctx); err != nil {
			return &OperationPhaseError{Phase: "authorization", Err: err}
		}
		return repo.holdRecoveryPoint(ctx, manifest.RecoveryPoint, manifest.RecoverySHA, manifest.ProtectUntil)
	}
	remaining, err := checkState(ctx)
	if err != nil {
		return false, false, err
	}
	ready, wrote, routeErr := g.applyRoutesWithUnits(ctx, approved, execute, func(ctx context.Context) error {
		if err := allow(ctx); err != nil {
			return err
		}
		n, err := checkState(ctx)
		if err != nil || n != len(release.units) {
			return errors.Join(errGatewayRetirement, err)
		}
		return nil
	}, units, nil)
	if !ready || !execute && remaining != 0 {
		return false, wrote, routeErr
	}
	if remaining > 0 {
		var stopErr error
		wrote, stopErr = g.stopNativeUnits(ctx, release.units, remaining, wrote, checkState, allow)
		if stopErr != nil {
			return false, wrote, errors.Join(routeErr, stopErr)
		}
	}
	if routes, _, err := g.current(ctx); err != nil || !bytes.Equal(routes, g.routes) {
		return false, wrote, errors.Join(errGatewayRetirement, routeErr, err)
	}
	hold, err := repo.recoveryProtection(manifest.RecoveryPoint, manifest.RecoverySHA)
	if err != nil {
		return false, wrote, errors.Join(errGatewayRetirement, routeErr, err)
	}
	if hold.Before(manifest.ProtectUntil) {
		if !execute {
			return false, wrote, routeErr
		}
		if err := allow(ctx); err != nil {
			return false, wrote, errors.Join(routeErr, err)
		}
		wrote = true
	}
	if manifest.ReclaimTreeSHA != "" {
		ready, changed, err := g.approvedNativeReclaim(ctx, repo, units, release, approved, manifest, execute, func(ctx context.Context) error {
			if err := allow(ctx); err != nil {
				return err
			}
			n, err := checkState(ctx)
			if err != nil || n != 0 {
				return errors.Join(errNativeReclaim, err)
			}
			routes, _, err := g.current(ctx)
			if err != nil || !bytes.Equal(routes, g.routes) {
				return errors.Join(errNativeReclaim, err)
			}
			return nil
		})
		return ready, wrote || changed, errors.Join(routeErr, err)
	}
	return true, wrote, routeErr
}

func (g *Gateway) stopNativeUnits(ctx context.Context, unitNames []string, remaining int, wrote bool,
	checkState func(context.Context) (int, error), allow func(context.Context) error,
) (bool, error) {
	for remaining > 0 {
		if err := allow(ctx); err != nil {
			return wrote, err
		}
		routes, _, routeErr := g.current(ctx)
		observed, stateErr := checkState(ctx)
		if routeErr != nil || !bytes.Equal(routes, g.routes) || stateErr != nil || observed != remaining {
			return wrote, errors.Join(errGatewayRetirement, routeErr, stateErr)
		}
		unit := unitNames[remaining-1]
		if err := runLNMPSystemctl(ctx, "stop", unit); err != nil {
			return true, &OperationPhaseError{Phase: "site_stop", Err: fmt.Errorf("stop %s: %w", unit, err)}
		}
		wrote = true
		remaining--
		observed, stateErr = checkState(ctx)
		if stateErr != nil || observed != remaining {
			return true, errors.Join(errGatewayRetirement, stateErr)
		}
	}
	return wrote, nil
}

func nativeRetirementRemaining(current, approved []string) (int, error) {
	if len(current) != len(approved) {
		return 0, errGatewayRetirement
	}
	remaining := 0
	for i, instance := range current {
		if instance == "" {
			continue
		}
		if i != remaining || instance != approved[i] {
			return 0, errors.New("native site instances changed after retirement approval")
		}
		remaining++
	}
	return remaining, nil
}
