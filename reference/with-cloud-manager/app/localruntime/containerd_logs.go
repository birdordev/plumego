package localruntime

import (
	"context"
	"slices"
	"strconv"
	"time"

	"with-cloud-manager/internal/provider"
)

func (c containerdSource) diagnosticLines(ctx context.Context, work ContainerLog) ([]provider.DiagnosticLine, error) {
	if err := c.verifyGuest(ctx); err != nil {
		return nil, err
	}
	ids, err := c.candidates(ctx)
	if err != nil {
		return nil, err
	}
	inspected, err := c.inspect(ctx, ids)
	if err != nil {
		return nil, err
	}
	for id, item := range inspected {
		if !c.matchesDiagnosticInstance(item, work) {
			continue
		}
		raw, err := c.guestOutput(ctx, 64<<10, true, "nerdctl", "", "logs", "--timestamps",
			"--tail", strconv.Itoa(work.Lines), "--since", work.Started.UTC().Format(time.RFC3339Nano), id)
		if err != nil {
			return nil, err
		}
		current, err := c.inspect(ctx, []string{id})
		if err != nil || !c.matchesDiagnosticInstance(current[id], work) {
			return nil, errObservation
		}
		if err := c.verifyGuest(ctx); err != nil {
			return nil, err
		}
		lines := provider.ProjectDiagnosticLines(raw, work.Lines)
		return slices.DeleteFunc(lines, func(line provider.DiagnosticLine) bool { return line.Time.Before(work.Started) }), nil
	}
	return nil, errObservation
}

func (c containerdSource) matchesDiagnosticInstance(item containerdInspection, work ContainerLog) bool {
	if !c.allows(item) {
		return false
	}
	projected := c.container(item)
	return projected.ID == work.UID && projected.Started != nil && sameContainerStart(*projected.Started, work.Started)
}
