package localruntime

import (
	"context"
	"errors"
)

func (cfg collectorConfig) runEngineResourceOperation(ctx context.Context, profiles []string, runtime string, op Operation, execute bool, authorize operationGate) (string, bool, error) {
	kind, creating := engineResourceAction(op.Plan.Action)
	var profileErr error
	for _, file := range profiles {
		p, err := cfg.openResourceEngine(file, runtime)
		if err != nil {
			profileErr = errors.Join(profileErr, operationError("profile", err))
			continue
		}
		if p.Name != op.Plan.Target {
			p.close()
			continue
		}
		defer p.close()
		target := p.target(kind, op.Plan.Resource)
		if target.name == "" {
			return "", false, errors.Join(profileErr, operationError("plan", ErrConflict))
		}
		if err := p.verifyEngine(ctx); err != nil {
			return "", false, errors.Join(profileErr, operationError("engine", err))
		}
		state, sent, err := p.executeResource(ctx, target, op, creating, execute, authorize)
		return state, sent, errors.Join(profileErr, err)
	}
	return "", false, errors.Join(profileErr, operationError("profile", ErrMissing))
}

func (p resourceEngine) executeResource(ctx context.Context, target engineResourceTarget, op Operation,
	creating, execute bool, authorize operationGate,
) (string, bool, error) {
	state, err := p.observe(ctx, target)
	if err != nil {
		return "", false, operationError("readback", err)
	}
	plan := op.Plan
	if !execute {
		if err := p.verifyResourceBinding(plan, target); err != nil {
			return "", false, operationError("plan", err)
		}
		if op.WriteAuthorizedAt == nil {
			return "", false, nil
		}
		if err := p.verifyEngine(ctx); err != nil {
			return "", false, operationError("engine", err)
		}
		return target.completion(state, op.ID, creating), false, nil
	}
	bound, err := p.plan(plan.Action, target, state.identity)
	if err != nil || bound != plan || creating == (state.identity != "") || state.attached {
		return "", false, operationError("plan", errors.Join(ErrConflict, err))
	}
	if authorize == nil {
		return "", false, operationError("authorization", ErrConflict)
	}
	var auth string
	if plan.Action == "pull-image" {
		auth, err = p.pullAuthorization(target)
		if err != nil {
			return "", false, operationError("registry_auth", err)
		}
	}
	if err := authorize(ctx); err != nil {
		return "", false, operationError("authorization", err)
	}
	if err := p.verifyEngine(ctx); err != nil {
		return "", false, operationError("engine", err)
	}
	current, err := p.observe(ctx, target)
	if err != nil || current != state || current.attached {
		return "", false, operationError("readback", errors.Join(ErrConflict, err))
	}
	writeErr := operationError("engine_write", p.mutate(ctx, target, state, op.ID, creating, auth))
	current, err = p.observe(ctx, target)
	if err != nil {
		return "", true, errors.Join(writeErr, operationError("readback", err))
	}
	if err := p.verifyEngine(ctx); err != nil {
		return "", true, errors.Join(writeErr, operationError("engine", err))
	}
	complete := target.completion(current, op.ID, creating)
	if complete == "" {
		return "", true, errors.Join(writeErr, operationError("readback", ErrConflict))
	}
	return complete, true, writeErr
}

func (p resourceEngine) verifyResourceBinding(plan OperationPlan, target engineResourceTarget) error {
	if p.runtime == "docker" || plan.Manifest != "" {
		prior, valid := plan.engineResourceBaseline()
		bound, err := p.plan(plan.Action, target, prior.Identity)
		if !valid || bound != plan || err != nil {
			return errors.Join(ErrConflict, err)
		}
		return nil
	}
	bound, err := p.plan(plan.Action, target, "")
	if err != nil || !plan.valid() {
		return errors.Join(ErrConflict, err)
	}
	_, creating := engineResourceAction(plan.Action)
	if !creating {
		// A successful removal leaves no resource from which to rebuild the approved baseline.
		bound.BaselineSHA256 = plan.BaselineSHA256
		bound.SHA256 = podmanResourceFingerprint(bound.ArtifactSHA256, bound.BaselineSHA256, bound.Action, bound.Resource)
	}
	if bound != plan {
		return ErrConflict
	}
	return nil
}

func (t engineResourceTarget) completion(current engineResourceState, operation string, creating bool) string {
	if creating && current.identity != "" && (t.kind == "image" || current.operation == operation) {
		return "present"
	}
	if !creating && current.identity == "" {
		return "absent"
	}
	return ""
}
