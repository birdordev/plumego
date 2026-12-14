package localruntime

import (
	"context"
	"net/http"
)

func validContainerLifecycleAction(action string) bool {
	_, control := containerAction(action)
	return action == "create" || action == "retire" || control
}

func lifecycleControlStatus(status string) string {
	switch status {
	case "configured":
		return "created"
	case "stopped":
		return "exited"
	default:
		return status
	}
}

func (s lifecycleContainerState) allows(action string) bool {
	switch action {
	case "create":
		return s.ID == ""
	case "retire":
		return s.ID != "" && s.stopped()
	default:
		control, ok := containerAction(action)
		return ok && s.ID != "" && control.canStartFrom(lifecycleControlStatus(s.Status))
	}
}

func (p containerLifecycle) writeRequest(ctx context.Context, op Operation, current lifecycleContainerState, network string) (*http.Request, error) {
	base := "http://docker/containers/" + current.ID
	switch op.Plan.Action {
	case "create":
		return p.createRequest(ctx, op.ID, network)
	case "retire":
		return http.NewRequestWithContext(ctx, http.MethodDelete, base+"?force=false&v=false", nil)
	default:
		control, ok := containerAction(op.Plan.Action)
		if !ok {
			return nil, ErrInvalid
		}
		return http.NewRequestWithContext(ctx, http.MethodPost, base+"/"+control.endpoint, nil)
	}
}

func (s lifecycleContainerState) controlCompletion(plan OperationPlan, summary containerLifecycleSummary) (string, bool) {
	control, ok := containerAction(plan.Action)
	if !ok || s.ID != summary.ContainerID || lifecycleControlStatus(s.Status) != control.to ||
		s.baseline(summary.Dependencies) == plan.BaselineSHA256 {
		return "", false
	}
	return control.receiptState(), true
}
