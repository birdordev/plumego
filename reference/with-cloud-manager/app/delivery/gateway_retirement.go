package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
)

var errGatewayRetirement = errors.New("cannot verify the site retirement or its protected recovery point")

type GatewayRetirement struct {
	ReclaimRuntime     bool   `json:"reclaim_runtime,omitempty"`
	Bundle             string `json:"bundle"`
	Repository         string `json:"repository"`
	RecoveryPoint      string `json:"recovery_point"`
	RecoverySHA256     string `json:"recovery_sha256"`
	StopSHA256         string `json:"stop_sha256"`
	StopArtifactSHA256 string `json:"stop_artifact_sha256"`
}

type GatewayRetirementWorkload struct {
	Project, Version, SHA256, ArtifactSHA256 string
}

func (g *Gateway) HasManagedRetirement() bool { return g.profile.Retirement != nil }

func (r GatewayRetirement) valid() bool {
	return safeAbsolute(r.Bundle) && safeAbsolute(r.Repository) && namePattern.MatchString(r.RecoveryPoint) &&
		hexDigestPattern.MatchString(r.RecoverySHA256) && hexDigestPattern.MatchString(r.StopSHA256) &&
		hexDigestPattern.MatchString(r.StopArtifactSHA256)
}

func (g *Gateway) loadRetirement() (ComposeBundle, error) {
	bundle, err := ReadComposeBundle(g.profile.Retirement.Bundle)
	if err != nil || recoveryDatabaseEngine(bundle.Application.Template) == "" {
		return ComposeBundle{}, errGatewayRetirement
	}
	for _, kept := range g.sites {
		if kept.bundle.Target.Port == bundle.Target.Port || kept.bundle.Application.Name == bundle.Application.Name {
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
	point, bundle := receipt.Point, g.retiring
	if err != nil || point.ComposeSHA256 != bundle.SHA256 || point.SourcePort != bundle.Target.Port ||
		point.Database.Manifest.EngineID != bundle.Target.EngineID || point.Application.HealthPath != bundle.Application.HealthPath {
		repo.close()
		return nil, errGatewayRetirement
	}
	return repo, nil
}

type gatewayRetirementStage func(context.Context, GatewayRetirementWorkload, bool, func(context.Context) error) (string, bool)

func (g *Gateway) ExecuteRetirement(ctx context.Context, approved GatewayIntent, execute bool,
	authorize func(context.Context) error, observeOrStop, reclaim gatewayRetirementStage,
) (bool, bool) {
	r := g.profile.Retirement
	if r == nil || observeOrStop == nil || r.ReclaimRuntime && reclaim == nil || g.fingerprint(approved.BaselineSHA256) != approved {
		return false, false
	}
	repo, err := g.lockRetirement(ctx)
	if err != nil {
		return false, false
	}
	defer repo.close()
	workload := GatewayRetirementWorkload{Project: g.retiring.Application.Name, Version: g.retiring.Application.Version,
		SHA256: r.StopSHA256, ArtifactSHA256: r.StopArtifactSHA256}
	if r.ReclaimRuntime {
		state, _ := reclaim(ctx, workload, false, nil)
		if state != "pending" && state != "reclaimed" {
			return false, false
		}
	}
	before, _ := observeOrStop(ctx, workload, false, nil)
	if before != "running" && before != "stopped" {
		return false, false
	}
	ready, wrote := g.applyRoutes(ctx, approved, execute, authorize)
	if !ready {
		return false, wrote
	}
	gate := func(require string) func(context.Context) error {
		return func(ctx context.Context) error {
			current, _, err := g.current(ctx)
			if err != nil || !bytes.Equal(current, g.routes) || authorize == nil {
				return errGatewayRetirement
			}
			if state, _ := observeOrStop(ctx, workload, false, nil); state != require {
				return errGatewayRetirement
			}
			return authorize(ctx)
		}
	}
	if before == "running" {
		if !execute {
			return false, wrote
		}
		state, stopped := observeOrStop(ctx, workload, true, gate("running"))
		wrote = wrote || stopped
		if state != "stopped" {
			return false, wrote
		}
	}
	if !r.ReclaimRuntime {
		return true, wrote
	}
	state, reclaimed := reclaim(ctx, workload, execute, gate("stopped"))
	return state == "reclaimed", wrote || reclaimed
}
