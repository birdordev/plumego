package commands

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"with-cloud-manager/internal/operations"
)

const capacitySettlementRetryWindow = 2 * time.Second

type AssetCapacityOperationsManifest struct {
	StartAt       time.Time                  `json:"start_at"`
	SettleSeconds int                        `json:"settle_seconds"`
	Cases         []OperationLatencyGateCase `json:"cases"`
}

type assetCapacityOperationsEvidence struct {
	From         time.Time                    `json:"from"`
	Until        time.Time                    `json:"until"`
	SettledAfter time.Time                    `json:"settled_after"`
	Cases        []operationLatencyGateResult `json:"cases,omitempty"`
	Issue        string                       `json:"issue,omitempty"`
	ThresholdMet bool                         `json:"threshold_met"`
}

func (m AssetCapacityOperationsManifest) valid(durationSeconds int) bool {
	window := operations.LatencyFilter{From: m.StartAt, Until: m.StartAt.Add(time.Duration(durationSeconds) * time.Second)}
	return m.SettleSeconds >= 0 && m.SettleSeconds <= int(24*time.Hour/time.Second) && window.Valid() &&
		validOperationLatencyCases(m.Cases, window)
}

func prepareCapacityOperations(manifest *AssetCapacityOperationsManifest, durationSeconds int) (*assetCapacityOperationsEvidence, error) {
	if manifest == nil {
		return nil, nil
	}
	start := manifest.StartAt.UTC()
	if !time.Now().Before(start) {
		return nil, errors.New("asset capacity operation workload start must be in the future")
	}
	until := start.Add(time.Duration(durationSeconds) * time.Second)
	return &assetCapacityOperationsEvidence{From: start, Until: until,
		SettledAfter: until.Add(time.Duration(manifest.SettleSeconds) * time.Second)}, nil
}

func (r *assetCapacityOperationsEvidence) collect(ctx context.Context, manifest AssetCapacityManifest, projectURL *url.URL,
	token string, transport http.RoundTripper,
) error {
	if err := waitForCapacityTime(ctx, r.SettledAfter); err != nil {
		return err
	}
	gate := OperationLatencyGateManifest{Tenant: manifest.Tenant, Project: manifest.Project,
		From: r.From, Until: r.Until, Cases: manifest.Operations.Cases}
	cases, passed, err := collectOperationLatencyCases(ctx, projectURL.JoinPath("operation-latency"), gate, r.SettledAfter,
		capacitySettlementRetryWindow, token, transport)
	r.Cases, r.ThresholdMet = cases, passed
	return err
}

func waitForCapacityTime(ctx context.Context, at time.Time) error {
	if delay := time.Until(at); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}
