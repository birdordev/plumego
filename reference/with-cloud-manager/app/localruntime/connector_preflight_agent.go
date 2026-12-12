package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"with-cloud-manager/app/clients/projecthttp"
)

func pollConnectorPreflight[C preflightCatalog, I preflightInput[C]](a agent, ctx context.Context, token, kind string, targets C,
	catalogErr error, prepare func(context.Context, I) (*OperationPlan, error),
) error {
	return pollLeasedConnectorPreflight(a, ctx, token, kind, targets, catalogErr,
		func(ctx context.Context, input I, _ string) (*OperationPlan, error) { return prepare(ctx, input) })
}

func pollLeasedConnectorPreflight[C preflightCatalog, I preflightInput[C]](a agent, ctx context.Context, token, kind string, targets C,
	catalogErr error, prepare func(context.Context, I, string) (*OperationPlan, error),
) error {
	body, err := json.Marshal(targets)
	if err != nil {
		return errors.Join(catalogErr, err)
	}
	var response bytes.Buffer
	req := projecthttp.Request{Target: a.target.JoinPath(kind + "-preflight-claim"), Method: http.MethodPost, Status: http.StatusOK, Body: body}
	if err := projecthttp.Run(ctx, req, token, nil, &response, a.transport); err != nil {
		return errors.Join(catalogErr, err)
	}
	var claim connectorPreflightClaim[I]
	if err := json.Unmarshal(response.Bytes(), &claim); err != nil {
		return errors.Join(catalogErr, err)
	}
	if claim.Work == nil {
		if claim.Lease != "" {
			return errors.Join(catalogErr, errObservation)
		}
		return catalogErr
	}
	work := *claim.Work
	if !work.valid() || !validConnectorPreflightLease(claim.Lease) {
		return errors.Join(catalogErr, errObservation)
	}
	receipt := connectorPreflightReceipt{Lease: claim.Lease, Status: "ineligible"}
	if !work.matches(targets) {
		err = ErrConflict
	} else {
		receipt.Plan, err = prepare(ctx, work, claim.Lease)
		switch {
		case err == nil:
			receipt.Status = "ready"
		case !errors.Is(err, ErrConflict) && !errors.Is(err, ErrMissing):
			receipt.Status = "unavailable"
		}
	}
	body, encodeErr := json.Marshal(receipt)
	if encodeErr != nil {
		return errors.Join(catalogErr, err, encodeErr)
	}
	token, tokenErr := a.token()
	if tokenErr != nil {
		return errors.Join(catalogErr, err, tokenErr)
	}
	req = projecthttp.Request{Target: a.target.JoinPath(kind+"-preflights", work.preflightID(), "receipt"),
		Method: http.MethodPut, Status: http.StatusOK, Body: body}
	return errors.Join(catalogErr, err, projecthttp.Run(ctx, req, token, nil, io.Discard, a.transport))
}
