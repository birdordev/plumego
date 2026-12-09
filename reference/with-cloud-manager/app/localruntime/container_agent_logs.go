package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/provider"
)

func (a agent) pollContainerLogs(ctx context.Context, engine string, read func(context.Context, ContainerLog) ([]provider.DiagnosticLine, error)) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	token, err := a.token()
	if err != nil {
		return err
	}
	var reply bytes.Buffer
	target := a.target.JoinPath("container-monitor", engine, "logs")
	claim := projecthttp.Request{Target: target.JoinPath("claim"), Method: http.MethodPost, Status: http.StatusOK}
	if err := projecthttp.Run(ctx, claim, token, nil, &reply, a.transport); err != nil {
		return err
	}
	var job containerLogClaim
	if err := json.Unmarshal(reply.Bytes(), &job); err != nil {
		return errObservation
	}
	if job.Work == nil {
		return nil
	}
	work := job.Work
	if !validLabel.MatchString(job.Lease) || !validLabel.MatchString(work.ID) || !validSHA(work.UID) ||
		work.Lines < 1 || work.Lines > 100 || work.Started.IsZero() || time.Now().After(work.ExpiresAt) {
		return errObservation
	}
	receipt := ContainerLogReceipt{Lease: job.Lease, Status: "unavailable"}
	readCtx, stop := context.WithTimeout(ctx, 12*time.Second)
	records, err := read(readCtx, *work)
	stop()
	if err == nil {
		receipt.Status, receipt.Lines = "ready", records
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return projecthttp.Run(ctx, projecthttp.Request{Target: target.JoinPath("results", work.ID), Method: http.MethodPut,
		Status: http.StatusOK, Body: raw}, token, nil, io.Discard, a.transport)
}
