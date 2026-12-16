package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

func (a agent) operationContext(ctx context.Context, op Operation, execute bool, input operationLeaseInput) (context.Context, context.CancelFunc) {
	if !execute {
		if op.Plan.projectDataOperation() {
			return context.WithTimeout(ctx, 14*time.Minute)
		}
		if op.Plan.Kind == nativeLNMPReleaseKind || op.Plan.Kind == projectRuntimeInstallKind || op.Plan.Kind == keeperApprovalKind || op.Plan.Kind == chRestoreKind || op.Plan.Kind == cacheAOFRestoreKind ||
			(op.Plan.Kind == workspaceCopyKind || op.Plan.Kind == workspaceMoveKind || op.Plan.Kind == workspaceRecycleKind) && op.Plan.Size > delivery.WorkspaceDownloadLimit ||
			op.Plan.Kind == workspaceArchiveKind && op.Plan.Size > 0 {
			return context.WithTimeout(ctx, 2*time.Minute+30*time.Second)
		}
		return context.WithTimeout(ctx, 20*time.Second)
	}
	deadline, _ := workDeadline(op)
	if input.Lease == "" || !op.Plan.renewable() {
		return context.WithTimeout(ctx, min(110*time.Second, time.Until(deadline)))
	}
	work, stop := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		stop(operationError("lease_renewal", a.maintainOperationLease(work, op, input, deadline)))
	}()
	return work, func() {
		stop(nil)
		<-done
	}
}

func (a agent) maintainOperationLease(ctx context.Context, op Operation, input operationLeaseInput, deadline time.Time) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	<-timer.C
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return context.DeadlineExceeded
		}
		interval := min(45*time.Second, remaining)
		timer.Reset(interval)
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		if time.Until(deadline) < 10*time.Second {
			return context.DeadlineExceeded
		}
		current, err := a.token()
		if err != nil {
			return err
		}
		call, cancel := context.WithTimeout(ctx, 8*time.Second)
		var result bytes.Buffer
		err = a.callOperationLease(call, current, op, input, "renew", &result)
		cancel()
		if err != nil {
			return err
		}
		var renewed Operation
		if err := json.Unmarshal(result.Bytes(), &renewed); err != nil {
			return err
		}
		if renewed.ID != op.ID || renewed.Status != operationClaimed || renewed.Plan != op.Plan {
			return errors.New("mismatched operation lease renewal")
		}
		next, ok := workDeadline(renewed)
		if !ok || next.Before(deadline) {
			return errors.New("invalid operation lease deadline")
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
