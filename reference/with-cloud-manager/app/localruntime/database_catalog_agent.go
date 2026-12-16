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

func (a agent) pollDatabaseCatalog(ctx context.Context, segment string) error {
	mysql := segment == mysqlCatalogSegment
	token, err := a.token()
	if err != nil {
		return err
	}
	claimTarget := a.target.JoinPath(segment, "claim")
	if !mysql {
		claimTarget.RawQuery = "access=2"
	}
	req := projecthttp.Request{Target: claimTarget, Method: http.MethodPost, Status: http.StatusOK}
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, req, token, nil, &response, a.transport); err != nil {
		return err
	}
	var claim databaseCatalogClaim
	if err := json.Unmarshal(response.Bytes(), &claim); err != nil {
		return err
	}
	if claim.Work == nil {
		return nil
	}
	work := claim.Work
	if !validConnectorPreflightLease(work.ID) || !validConnectorPreflightLease(work.Lease) || !validSHA(work.Generation) ||
		!work.databaseCatalogSelection.valid() || work.mysql() != mysql || !protectionScheduleName.MatchString(work.Instance) || !work.validFilter(work.Filter) || !work.validAfter() {
		return errObservation
	}
	receipt := databaseCatalogReceipt{Lease: work.Lease, Status: "unavailable"}
	receipt.Page, err = a.readDatabaseCatalog(ctx, *work)
	if err == nil {
		receipt.Status = "ready"
	}
	body, encodeErr := json.Marshal(receipt)
	if encodeErr != nil {
		return errors.Join(err, encodeErr)
	}
	token, tokenErr := a.token()
	if tokenErr != nil {
		return errors.Join(err, tokenErr)
	}
	req = projecthttp.Request{Target: a.target.JoinPath(segment, "receipts", work.ID),
		Method: http.MethodPut, Status: http.StatusOK, Body: body}
	return errors.Join(err, projecthttp.Run(ctx, req, token, nil, io.Discard, a.transport))
}

func (a agent) readDatabaseCatalog(ctx context.Context, work databaseCatalogWork) (*databaseCatalogPage, error) {
	if work.mysql() {
		for _, source := range a.config.MySQLInventorySources {
			if source.Name == work.Instance && source.generation() == work.Generation {
				if work.kind() == mysqlObjectGrantsView {
					return queryMySQLObjectGrants(ctx, source, work)
				}
				if work.kind() == mysqlRoleAccessView {
					return queryMySQLRoleCatalog(ctx, source, work)
				}
				if work.kind() == mysqlGrantsView {
					return queryMySQLGrantCatalog(ctx, source, work)
				}
				return queryMySQLCatalog(ctx, source, work)
			}
		}
	} else {
		for _, source := range a.config.PostgresInventorySources {
			if source.Name == work.Instance && source.generation() == work.Generation {
				return queryPostgresAccessCatalog(ctx, source, work)
			}
		}
	}
	return nil, errObservation
}
