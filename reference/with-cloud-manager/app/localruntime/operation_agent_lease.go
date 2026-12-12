package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
)

func (a agent) operationContext(ctx context.Context, op Operation, execute bool, input operationLeaseInput) (context.Context, context.CancelFunc) {
	if !execute {
		if op.Plan.Kind == projectRuntimeInstallKind || op.Plan.Kind == keeperApprovalKind || op.Plan.Kind == chRestoreKind || op.Plan.Kind == cacheAOFRestoreKind {
			return context.WithTimeout(ctx, 2*time.Minute+30*time.Second)
		}
		return context.WithTimeout(ctx, 20*time.Second)
	}
	deadline, _ := workDeadline(op)
	if input.Lease == "" || !op.Plan.renewable() {
		return context.WithTimeout(ctx, min(110*time.Second, time.Until(deadline)))
	}
	work, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer stop()
		a.maintainOperationLease(work, op, input, deadline)
	}()
	return work, func() {
		stop()
		<-done
	}
}

func (a agent) maintainOperationLease(ctx context.Context, op Operation, input operationLeaseInput, deadline time.Time) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	<-timer.C
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return
		}
		interval := min(45*time.Second, remaining)
		timer.Reset(interval)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if time.Until(deadline) < 10*time.Second {
			return
		}
		current, err := a.token()
		if err != nil {
			return
		}
		call, cancel := context.WithTimeout(ctx, 8*time.Second)
		var result bytes.Buffer
		err = a.callOperationLease(call, current, op, input, "renew", &result)
		cancel()
		var renewed Operation
		if err != nil || json.Unmarshal(result.Bytes(), &renewed) != nil ||
			renewed.ID != op.ID || renewed.Status != operationClaimed || renewed.Plan != op.Plan {
			return
		}
		next, ok := workDeadline(renewed)
		if !ok || next.Before(deadline) {
			return
		}
		deadline = next
	}
}

func (a agent) callOperationLease(ctx context.Context, token string, op Operation, input operationLeaseInput, action string, out io.Writer) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return projecthttp.Run(ctx, projecthttp.Request{
		Target: a.target.JoinPath("operations", op.ID, action), Method: http.MethodPost, Body: body, Status: http.StatusOK,
	}, token, nil, out, a.transport)
}
