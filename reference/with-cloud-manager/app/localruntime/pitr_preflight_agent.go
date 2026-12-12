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

func (a agent) pollPITRPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describePITRProfiles(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, pitrSegment, targets, catalogErr,
		func(ctx context.Context, work pitrPreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := a.prepareLeasedPITR(ctx, work, lease, targets[work.Profile].Engine, paths[work.Profile])
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}

type pitrHeartbeatResult struct {
	catalogErr error
	leaseErr   error
}

func (a agent) prepareLeasedPITR(ctx context.Context, work pitrPreflightInput, lease, engine, path string) (*OperationPlan, error, error) {
	limit, stop := context.WithTimeout(ctx, 90*time.Minute)
	defer stop()
	job, cancel := context.WithCancel(limit)
	defer cancel()
	tick := time.NewTicker(8 * time.Second)
	defer tick.Stop()
	done := make(chan pitrHeartbeatResult, 1)
	go func() {
		done <- a.renewPITRPreflight(job, work, lease, tick.C)
		cancel()
	}()
	plan, err := preparePITRPreflight(job, work, engine, path)
	cancel()
	result := <-done
	if err := errors.Join(err, result.leaseErr); err != nil {
		return nil, result.catalogErr, err
	}
	return plan, result.catalogErr, nil
}

func (a agent) renewPITRPreflight(ctx context.Context, work pitrPreflightInput, lease string, ticks <-chan time.Time) pitrHeartbeatResult {
	var result pitrHeartbeatResult
	for {
		select {
		case <-ctx.Done():
			return result
		case <-ticks:
		}
		call, cancel := context.WithTimeout(ctx, 6*time.Second)
		catalogErr, err := a.refreshPITRPreflight(call, work, lease)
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

func (a agent) refreshPITRPreflight(ctx context.Context, work pitrPreflightInput, lease string) (catalogErr, leaseErr error) {
	token, err := a.token()
	if err != nil {
		return nil, err
	}
	targets, _, catalogErr := describePITRProfiles(ctx, a.config)
	if !work.matches(targets) {
		return catalogErr, ErrConflict
	}
	body, err := json.Marshal(preflightRenewal[pitrTargets]{Lease: lease, Targets: targets})
	if err != nil {
		return catalogErr, err
	}
	req := projecthttp.Request{Target: a.target.JoinPath(pitrSegment+"-preflights", work.ID, "renew"), Method: http.MethodPost,
		Status: http.StatusOK, Body: body}
	return catalogErr, projecthttp.Run(ctx, req, token, nil, io.Discard, a.transport)
}
