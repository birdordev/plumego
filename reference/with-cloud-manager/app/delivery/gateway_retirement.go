package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

var errGatewayRetirement = errors.New("cannot verify the site retirement or its protected recovery point")

type GatewayRetirement struct {
	ConsoleRecoveryPoints []string   `json:"console_recovery_points,omitempty"`
	ProtectUntil          *time.Time `json:"protect_until,omitempty"`
	ReclaimRuntime        bool       `json:"reclaim_runtime,omitempty"`
	Bundle                string     `json:"bundle"`
	Repository            string     `json:"repository"`
	RecoveryPoint         string     `json:"recovery_point"`
	RecoverySHA256        string     `json:"recovery_sha256"`
	StopSHA256            string     `json:"stop_sha256"`
	StopArtifactSHA256    string     `json:"stop_artifact_sha256"`
}

type GatewayRetirementWorkload struct {
	Project, Version, SHA256, ArtifactSHA256 string
}

func (g *Gateway) HasManagedRetirement() bool { return g.profile.Retirement != nil }

func (r GatewayRetirement) valid() bool {
	return safeAbsolute(r.Bundle) && safeAbsolute(r.Repository) && namePattern.MatchString(r.RecoveryPoint) &&
		hexDigestPattern.MatchString(r.RecoverySHA256) && hexDigestPattern.MatchString(r.StopSHA256) &&
		hexDigestPattern.MatchString(r.StopArtifactSHA256) && validConsoleRecoveryPoints(r.ConsoleRecoveryPoints) &&
		(r.ProtectUntil == nil || validRecoveryProtectionDeadline(*r.ProtectUntil))
}

func (g *Gateway) loadRetirement() (ComposeBundle, error) {
	bundle, err := ReadComposeBundle(g.profile.Retirement.Bundle)
	if err != nil || recoveryDatabaseEngine(bundle.Application.Template) == "" {
		return ComposeBundle{}, errGatewayRetirement
	}
	for _, kept := range g.sites {
		if kept.port() == bundle.Target.Port || kept.name() == bundle.Application.Name ||
			kept.native != nil && kept.native.site.MySQLPort == bundle.Target.Port {
			return ComposeBundle{}, errGatewayRetirement
		}
	}
	return bundle, nil
}

func (g *Gateway) retirementRouteMatches(route gatewayRoute) bool {
	if route.ID != g.routePrefix()+route.host() || !route.Terminal {
		return false
	}
	canonical, err := json.Marshal(route.Handle)
	expected, _ := json.Marshal([]map[string]any{{"handler": "reverse_proxy",
		"upstreams": []map[string]string{{"dial": "127.0.0.1:" + strconv.Itoa(g.retiring.Target.Port)}}}})
	return err == nil && bytes.Equal(canonical, expected)
}

func (g *Gateway) lockRetirement(ctx context.Context) (*snapshotRepository, error) {
	r := g.profile.Retirement
	repo, err := openRecoveryRepository(ctx, r.Repository)
	if err != nil {
		return nil, errGatewayRetirement
	}
	receipt, err := repo.verifyRecoveryPoint(ctx, r.RecoveryPoint, r.RecoverySHA256)
	if err != nil || !g.matchesRetirementPoint(receipt.Point) {
		repo.close()
		return nil, errGatewayRetirement
	}
	return repo, nil
}

type gatewayRetirementStage func(context.Context, GatewayRetirementWorkload, bool, func(context.Context) error) (string, bool)

func (g *Gateway) ExecuteRetirement(ctx context.Context, approved GatewayIntent, execute bool,
	authorize func(context.Context) error, observeOrStop, reclaim gatewayRetirementStage,
) (bool, bool, error) {
	r := g.profile.Retirement
	if r == nil || observeOrStop == nil || r.ReclaimRuntime && reclaim == nil || g.fingerprint(approved.BaselineSHA256) != approved {
		return false, false, errGatewayRetirement
	}
	repo, err := g.lockRetirement(ctx)
	if err != nil {
		return false, false, err
	}
	defer repo.close()
	workload := g.retirementWorkload()
	if r.ReclaimRuntime {
		state, _ := reclaim(ctx, workload, false, nil)
		if state != "pending" && state != "reclaimed" {
			return false, false, errGatewayRetirement
		}
	}
	before, _ := observeOrStop(ctx, workload, false, nil)
	if before != "running" && before != "stopped" {
		return false, false, errGatewayRetirement
	}
	writeGate := authorize
	if r.ProtectUntil != nil && authorize != nil {
		writeGate = func(ctx context.Context) error {
			if !r.ProtectUntil.After(time.Now()) {
				return errGatewayRetirement
			}
			if err := authorize(ctx); err != nil {
				return err
			}
			return repo.holdRecoveryPoint(ctx, r.RecoveryPoint, r.RecoverySHA256, *r.ProtectUntil)
		}
	}
	ready, wrote, routeErr := g.applyRoutes(ctx, approved, execute, writeGate)
	if !ready {
		return false, wrote, routeErr
	}
	var gateErr error
	gate := func(require string) func(context.Context) error {
		return func(ctx context.Context) (retErr error) {
			defer func() {
				if retErr != nil {
					gateErr = errors.Join(gateErr, retErr)
				}
			}()
			current, _, err := g.current(ctx)
			if err != nil || !bytes.Equal(current, g.routes) || authorize == nil {
				return errors.Join(errGatewayRetirement, err)
			}
			if state, _ := observeOrStop(ctx, workload, false, nil); state != require {
				return errGatewayRetirement
			}
			if err := writeGate(ctx); err != nil {
				return &OperationPhaseError{Phase: "authorization", Err: err}
			}
			return nil
		}
	}
	if before == "running" {
		if !execute {
			return false, wrote, routeErr
		}
		state, stopped := observeOrStop(ctx, workload, true, gate("running"))
		wrote = wrote || stopped
		if state != "stopped" {
			return false, wrote, errors.Join(routeErr, gateErr)
		}
	}
	if r.ReclaimRuntime {
		state, reclaimed := reclaim(ctx, workload, execute, gate("stopped"))
		wrote = wrote || reclaimed
		if state != "reclaimed" {
			if execute && gateErr == nil {
				gateErr = errGatewayRetirement
			}
			return false, wrote, errors.Join(routeErr, gateErr)
		}
	}
	if r.ProtectUntil == nil {
		return true, wrote, routeErr
	}
	protected, err := repo.recoveryProtection(r.RecoveryPoint, r.RecoverySHA256)
	if err != nil {
		return false, wrote, errors.Join(routeErr, err)
	}
	if protected.Before(*r.ProtectUntil) {
		if !execute {
			return false, wrote, routeErr
		}
		if err := gate("stopped")(ctx); err != nil {
			return false, wrote, errors.Join(routeErr, err)
		}
		return true, true, routeErr
	}
	return true, wrote, routeErr
}
