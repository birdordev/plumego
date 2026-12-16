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

func (a agent) pollPostgresCatalog(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	claimTarget := a.target.JoinPath(postgresCatalogSegment, "claim")
	claimTarget.RawQuery = "access=2"
	req := projecthttp.Request{Target: claimTarget, Method: http.MethodPost, Status: http.StatusOK}
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, req, token, nil, &response, a.transport); err != nil {
		return err
	}
	var claim postgresCatalogClaim
	if err := json.Unmarshal(response.Bytes(), &claim); err != nil {
		return err
	}
	if claim.Work == nil {
		return nil
	}
	work := claim.Work
	if !validConnectorPreflightLease(work.ID) || !validConnectorPreflightLease(work.Lease) || !validSHA(work.Generation) ||
		!work.postgresCatalogSelection.valid() || !protectionScheduleName.MatchString(work.Instance) || !validPostgresCatalogText(work.Filter) || !validPostgresCatalogText(work.After) {
		return errObservation
	}
	receipt := postgresCatalogReceipt{Lease: work.Lease, Status: "unavailable"}
	for _, source := range a.config.PostgresInventorySources {
		if source.Name == work.Instance && source.generation() == work.Generation {
			receipt.Page, err = queryPostgresAccessCatalog(ctx, source, *work)
			if err == nil {
				receipt.Status = "ready"
			}
			break
		}
	}
	body, encodeErr := json.Marshal(receipt)
	if encodeErr != nil {
		return errors.Join(err, encodeErr)
	}
	token, tokenErr := a.token()
	if tokenErr != nil {
		return errors.Join(err, tokenErr)
	}
	req = projecthttp.Request{Target: a.target.JoinPath(postgresCatalogSegment, "receipts", work.ID),
		Method: http.MethodPut, Status: http.StatusOK, Body: body}
	return errors.Join(err, projecthttp.Run(ctx, req, token, nil, io.Discard, a.transport))
}
