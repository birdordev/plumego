package localruntime

import (
	"context"
	"net/http"
	"time"
)

const containerLifecycleNotDispatched = "container_lifecycle_not_dispatched"

func containerLifecycleOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool, *ContainerLifecycleEvidence) {
	summary, ok := op.Plan.containerLifecycleSummary()
	if !ok {
		return "", false, nil
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return containerLifecycleNotDispatched, false, nil
	}
	profile := siteProfile(cfg.ContainerLifecycles, op.Plan, func(p ContainerLifecycleProfile) (string, string) {
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false, nil
	}
	p, err := openContainerLifecycle(profile)
	if err != nil {
		return "", false, nil
	}
	defer p.close()
	bound, err := p.plan(op.Plan.Action, summary.Dependencies, lifecycleContainerState{ID: summary.ContainerID})
	if err != nil || bound.Manifest != op.Plan.Manifest || bound.ArtifactSHA256 != op.Plan.ArtifactSHA256 ||
		bound.Resource != op.Plan.Resource {
		return "", false, nil
	}
	if !execute {
		state, evidence := p.completion(ctx, op, summary)
		return state, false, evidence
	}
	return p.executeLifecycle(ctx, op, summary, authorize)
}

func (p containerLifecycle) executeLifecycle(ctx context.Context, op Operation, summary containerLifecycleSummary, authorize operationGate) (string, bool, *ContainerLifecycleEvidence) {
	action := op.Plan.Action
	deps, current, err := p.preflight(ctx, action)
	if err != nil {
		return "", false, nil
	}
	fingerprint := deps.fingerprint()
	plan, err := p.plan(action, fingerprint, current)
	if err != nil || plan != op.Plan || authorize == nil || authorize(ctx) != nil {
		return "", false, nil
	}
	againDeps, again, err := p.preflight(ctx, action)
	if err != nil || current != again || fingerprint != againDeps.fingerprint() {
		return "", false, nil
	}
	requestCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	var request *http.Request
	if action == "create" {
		request, err = p.createRequest(requestCtx, op.ID, deps.NetworkName)
	} else {
		request, err = http.NewRequestWithContext(requestCtx, http.MethodDelete,
			"http://docker/containers/"+current.ID+"?force=false&v=false", nil)
	}
	if err != nil {
		cancel()
		return "", false, nil
	}
	dispatchContainerLifecycleRequest(p.client, request)
	cancel()
	state, evidence := p.completion(ctx, op, summary)
	return state, true, evidence
}

func (p containerLifecycle) completion(ctx context.Context, op Operation, summary containerLifecycleSummary) (string, *ContainerLifecycleEvidence) {
	if !p.checkEngine(ctx) {
		return "", nil
	}
	deps, err := p.dependencies(ctx)
	if err != nil || deps.fingerprint() != summary.Dependencies {
		return "", nil
	}
	state, err := p.inspect(ctx, p.Container, deps.NetworkName)
	if err != nil {
		return "", nil
	}
	if op.Plan.Action == "create" {
		if state.ID != "" && (state.Status == "created" || state.Status == "configured") && state.Operation == op.ID && p.checkEngine(ctx) {
			return "created", &ContainerLifecycleEvidence{ContainerID: state.ID}
		}
		return "", nil
	}
	removed, err := p.inspect(ctx, summary.ContainerID, deps.NetworkName)
	if err == nil && removed.ID == "" && state.ID == "" && p.checkEngine(ctx) {
		return "retired", &ContainerLifecycleEvidence{ContainerID: summary.ContainerID}
	}
	return "", nil
}
