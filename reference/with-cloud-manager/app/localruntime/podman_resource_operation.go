package localruntime

import "context"

func runPodmanResourceOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool) {
	kind, creating := podmanAction(op.Plan.Action)
	for _, file := range config.PodmanResources {
		p, err := openPodmanResources(file)
		if err != nil {
			continue
		}
		if p.Name != op.Plan.Target {
			p.close()
			continue
		}
		defer p.close()
		target := p.target(kind, op.Plan.Resource)
		if target.name == "" || !p.checkEngine(ctx) {
			return "", false
		}
		return p.executeResource(ctx, target, op, creating, execute, authorize)
	}
	return "", false
}

func (p podmanResources) executeResource(ctx context.Context, target podmanResourceTarget, op Operation,
	creating, execute bool, authorize operationGate,
) (string, bool) {
	state, err := p.observe(ctx, target)
	if err != nil {
		return "", false
	}
	plan := op.Plan
	if !execute {
		bound, err := p.plan(plan.Action, target, "")
		if err != nil || bound.ArtifactSHA256 != plan.ArtifactSHA256 ||
			bound.SHA256 != podmanResourceFingerprint(plan.ArtifactSHA256, plan.BaselineSHA256, plan.Action, target.logical) ||
			op.WriteAuthorizedAt == nil || !p.checkEngine(ctx) {
			return "", false
		}
		return target.completion(state, op.ID, creating), false
	}
	bound, err := p.plan(plan.Action, target, state.identity)
	if err != nil || bound != plan || creating == (state.identity != "") || state.attached ||
		authorize == nil || authorize(ctx) != nil || !p.checkEngine(ctx) {
		return "", false
	}
	current, err := p.observe(ctx, target)
	if err != nil || current != state || current.attached {
		return "", false
	}
	p.mutate(ctx, target, op.ID, creating)
	current, err = p.observe(ctx, target)
	if err != nil || !p.checkEngine(ctx) {
		return "", true
	}
	return target.completion(current, op.ID, creating), true
}

func (t podmanResourceTarget) completion(current podmanResourceState, operation string, creating bool) string {
	if creating && current.identity != "" && (t.kind == "image" || current.operation == operation) {
		return "present"
	}
	if !creating && current.identity == "" {
		return "absent"
	}
	return ""
}
