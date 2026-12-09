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

func (a agent) runOperation(ctx context.Context, token string) error {
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, projecthttp.Request{
		Target: a.target.JoinPath("operation-claim"), Method: http.MethodPost, Status: http.StatusOK,
	}, token, nil, &response, a.transport); err != nil {
		return err
	}
	var work OperationWork
	if json.Unmarshal(response.Bytes(), &work) != nil {
		return errObservation
	}
	if work.Mode == "idle" && work.Operation == nil {
		return nil
	}
	op := work.Operation
	if op == nil || !validLabel.MatchString(op.ID) || !op.Plan.valid() ||
		(work.Mode != "execute" && work.Mode != "observe") {
		return errObservation
	}
	execute := work.Mode == "execute"
	deadline, valid := workDeadline(*op)
	if execute && (!valid || !time.Now().Before(deadline) || op.Status != operationClaimed) {
		return errObservation
	}
	timeout := 20 * time.Second
	if execute {
		timeout = min(110*time.Second, time.Until(deadline))
	}
	workCtx, cancel := context.WithTimeout(ctx, timeout)
	state, dispatched := runLocalOperation(workCtx, a.config, *op, execute)
	cancel()
	receipt := OperationReceipt{SHA256: op.Plan.SHA256, Status: operationUncertain, State: "unverified"}
	switch {
	case op.Plan.matchesState(state):
		receipt.Status, receipt.State = operationSucceeded, state
	case execute && !dispatched:
		receipt.Status, receipt.State = operationRejected, "precondition_failed"
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return projecthttp.Run(ctx, projecthttp.Request{
		Target: a.target.JoinPath("operations", op.ID, "receipt"),
		Method: http.MethodPut, Body: body, Status: http.StatusOK,
	}, token, nil, io.Discard, a.transport)
}

func runLocalOperation(ctx context.Context, config collectorConfig, op Operation, execute bool) (string, bool) {
	switch op.Plan.Kind {
	case "compose":
		return composeOperation(ctx, config, op, execute)
	case "kubernetes-release":
		return kubernetesReleaseOperation(ctx, config, op, execute)
	case "colima-profile", "lima-vm":
		return vmOperation(ctx, config, op, execute)
	default:
		return "", false
	}
}
