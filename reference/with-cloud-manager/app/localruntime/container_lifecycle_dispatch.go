package localruntime

import (
	"context"
	"errors"
	"time"
)

const containerLifecycleNotDispatched = "container_lifecycle_not_dispatched"

func containerLifecycleOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool, *ContainerLifecycleEvidence, error) {
	summary, ok := op.Plan.containerLifecycleSummary()
	if !ok {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return containerLifecycleNotDispatched, false, nil, nil
	}
	if execute && op.Plan.containerLifecycleCatalogBound() && !cfg.ContainerLifecycleConsole {
		return "", false, nil, operationError("authorization", ErrConflict)
	}
	profile := siteProfile(cfg.ContainerLifecycles, op.Plan, func(p ContainerLifecycleProfile) (string, string) {
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false, nil, operationError("profile", ErrMissing)
	}
	p, err := openContainerLifecycle(profile)
	if err != nil {
		return "", false, nil, operationError("profile", err)
	}
	defer p.close()
	bound, err := p.plan(op.Plan.Action, summary.Dependencies, lifecycleContainerState{
		ID: summary.ContainerID, Status: summary.SourceStatus,
	}, op.Plan.Generation)
	if err != nil || bound.Manifest != op.Plan.Manifest || bound.ArtifactSHA256 != op.Plan.ArtifactSHA256 ||
		bound.Resource != op.Plan.Resource {
		return "", false, nil, operationError("plan", errors.Join(ErrConflict, err))
	}
	if !execute {
		state, evidence, err := p.completion(ctx, op, summary, true)
		return state, false, evidence, operationError("readback", err)
	}
	return p.executeLifecycle(ctx, op, summary, authorize)
}

func (p containerLifecycle) executeLifecycle(ctx context.Context, op Operation, summary containerLifecycleSummary, authorize operationGate) (string, bool, *ContainerLifecycleEvidence, error) {
	action := op.Plan.Action
	deps, current, err := p.preflight(ctx, action)
	if err != nil {
		return "", false, nil, operationError("preflight", err)
	}
	fingerprint, err := deps.fingerprint()
	if err != nil {
		return "", false, nil, operationError("plan", err)
	}
	plan, err := p.plan(action, fingerprint, current, op.Plan.Generation)
	if err != nil || plan != op.Plan {
		return "", false, nil, operationError("plan", errors.Join(ErrConflict, err))
	}
	if authorize == nil {
		return "", false, nil, operationError("authorization", ErrConflict)
	}
	if err := authorize(ctx); err != nil {
		return "", false, nil, operationError("authorization", err)
	}
	againDeps, again, err := p.preflight(ctx, action)
	if err != nil || current != again {
		return "", false, nil, operationError("preflight", errors.Join(ErrConflict, err))
	}
	againFingerprint, err := againDeps.fingerprint()
	if err != nil || fingerprint != againFingerprint {
		return "", false, nil, operationError("preflight", errors.Join(ErrConflict, err))
	}
	requestCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	request, err := p.writeRequest(requestCtx, op, current, deps.NetworkName)
	if err != nil {
		cancel()
		return "", false, nil, operationError("request", err)
	}
	writeErr := operationError("engine_write", executeEngineWrite(p.client, request, 4096, nil))
	cancel()
	state, evidence, err := p.completion(ctx, op, summary, false)
	if state == "" && err == nil {
		err = ErrConflict
	}
	return state, true, evidence, errors.Join(writeErr, operationError("readback", err))
}

func (p containerLifecycle) completion(ctx context.Context, op Operation, summary containerLifecycleSummary, legacyReadback bool) (string, *ContainerLifecycleEvidence, error) {
	if err := p.verifyEngine(ctx); err != nil {
		return "", nil, err
	}
	deps, err := p.dependencies(ctx)
	if err != nil {
		return "", nil, err
	}
	matches, err := deps.matchesReadback(summary.Dependencies, legacyReadback)
	if err != nil || !matches {
		return "", nil, errors.Join(ErrConflict, err)
	}
	state, err := p.inspect(ctx, p.Container, deps.NetworkName)
	if err != nil {
		return "", nil, err
	}
	var result, id string
	switch op.Plan.Action {
	case "create":
		if state.ID != "" && p.Runtime == "podman" && p.Limits != (ContainerResourceLimits{}) {
			if err := p.verifyPodmanCgroupMode(ctx, state.ID); err != nil {
				return "", nil, err
			}
		}
		if state.ID != "" && (state.Status == "created" || state.Status == "configured") && state.Operation == op.ID {
			result, id = "created", state.ID
		}
	case "retire":
		removed, err := p.inspect(ctx, summary.ContainerID, deps.NetworkName)
		if err != nil {
			return "", nil, err
		}
		if removed.ID == "" && state.ID == "" {
			result, id = "retired", summary.ContainerID
		}
	default:
		if observed, ok := state.controlCompletion(op.Plan, summary); ok {
			result, id = observed, state.ID
		}
	}
	if result == "" {
		return "", nil, nil
	}
	if err := p.verifyEngine(ctx); err != nil {
		return "", nil, err
	}
	if result == "running" && p.Runtime == "podman" && p.Limits != (ContainerResourceLimits{}) {
		if err := p.verifyLivePodmanLimits(ctx, state, deps.NetworkName, nil); err != nil {
			return "", nil, err
		}
	}
	return result, &ContainerLifecycleEvidence{ContainerID: id}, nil
}
