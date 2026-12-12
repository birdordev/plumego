package localruntime

import (
	"errors"
	"slices"
	"strings"

	"with-cloud-manager/app/delivery"
)

func operationError(phase string, err error) error {
	if err == nil {
		return nil
	}
	return &delivery.OperationPhaseError{Phase: phase, Err: err}
}

func operationFailurePhases(err error) string {
	var phases []string
	stack := []error{err}
	for len(stack) > 0 {
		current := stack[0]
		stack = stack[1:]
		if joined, ok := current.(interface{ Unwrap() []error }); ok {
			stack = append(stack, joined.Unwrap()...)
			continue
		}
		name := "preflight"
		var failure *delivery.OperationPhaseError
		if errors.As(current, &failure) {
			name = failure.Phase
		}
		if !slices.Contains(phases, name) {
			phases = append(phases, name)
		}
	}
	slices.Sort(phases)
	return strings.Join(phases, ",")
}
