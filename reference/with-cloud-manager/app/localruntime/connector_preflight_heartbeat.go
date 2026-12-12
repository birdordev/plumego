package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
)

type preflightHeartbeatResult struct {
	catalogErr error
	leaseErr   error
}

func runPreflightWithHeartbeat(ctx context.Context, prepare func(context.Context) (*OperationPlan, error),
	refresh func(context.Context) (error, error),
) (*OperationPlan, error, error) {
	limit, stop := context.WithTimeout(ctx, 90*time.Minute)
	defer stop()
	job, cancel := context.WithCancel(limit)
	defer cancel()
	tick := time.NewTicker(8 * time.Second)
	defer tick.Stop()
	done := make(chan preflightHeartbeatResult, 1)
	go func() {
		done <- renewPreflightUntilDone(job, tick.C, refresh)
		cancel()
	}()
	plan, err := prepare(job)
	cancel()
	result := <-done
	if err := errors.Join(err, result.leaseErr); err != nil {
		return nil, result.catalogErr, err
	}
	return plan, result.catalogErr, nil
}

func renewPreflightUntilDone(ctx context.Context, ticks <-chan time.Time, refresh func(context.Context) (error, error)) preflightHeartbeatResult {
	var result preflightHeartbeatResult
	for {
		select {
		case <-ctx.Done():
			return result
		case <-ticks:
		}
		call, cancel := context.WithTimeout(ctx, 6*time.Second)
		catalogErr, err := refresh(call)
		cancel()
		if catalogErr != nil {
			result.catalogErr = catalogErr
		}
		if err != nil && ctx.Err() == nil {
			result.leaseErr = err
			return result
		}
	}
}

func refreshConnectorPreflight[C preflightCatalog, I preflightInput[C]](a agent, ctx context.Context, segment string, work I, lease string,
	describe func(context.Context, collectorConfig) (C, map[string]string, error),
) (catalogErr, leaseErr error) {
	token, err := a.token()
	if err != nil {
		return nil, err
	}
	targets, _, catalogErr := describe(ctx, a.config)
	if !work.matches(targets) {
		return catalogErr, ErrConflict
	}
	body, err := json.Marshal(preflightRenewal[C]{Lease: lease, Targets: targets})
	if err != nil {
		return catalogErr, err
	}
	req := projecthttp.Request{Target: a.target.JoinPath(segment+"-preflights", work.preflightID(), "renew"), Method: http.MethodPost,
		Status: http.StatusOK, Body: body}
	return catalogErr, projecthttp.Run(ctx, req, token, nil, io.Discard, a.transport)
}
