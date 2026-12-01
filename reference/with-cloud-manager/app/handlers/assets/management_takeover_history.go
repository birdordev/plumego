package assets

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

const ManagementTakeoverHistoryRoute = ManagementTakeoverQueueRoute + "/history"
const ManagementTakeoverRecordRoute = ManagementTakeoverQueueRoute + "/:request"

func ManagementTakeoverRecordHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return managementTakeoverReadHandler(logger, func(ctx context.Context, r *http.Request, token string) (any, error) {
		if r.URL.RawQuery != "" {
			return nil, inventory.ErrInvalidQuery
		}
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		return store.ReadTakeoverRecord(ctx, token, scope, router.Param(r, "request"))
	})
}

func ManagementTakeoverHistoryHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return managementTakeoverReadHandler(logger, func(ctx context.Context, r *http.Request, token string) (any, error) {
		if len(r.URL.RawQuery) > 8192 {
			return nil, inventory.ErrInvalidQuery
		}
		values, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(values["status"]) > 1 {
			return nil, inventory.ErrInvalidQuery
		}
		status := values.Get("status")
		values.Del("status")
		q, err := assetQueryValues(r, values, false)
		if err != nil {
			return nil, err
		}
		return store.ListTakeoverHistory(ctx, token, q, status)
	})
}

func managementTakeoverReadHandler(logger plumelog.StructuredLogger, read func(context.Context, *http.Request, string) (any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		result, err := read(ctx, r, token)
		if errors.Is(err, inventory.ErrInvalidQuery) {
			err = identity.ErrAccountInvalid
		}
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, result, nil); err != nil {
			logger.Warn("management takeover read response write failed", plumelog.Fields{})
		}
	})
}
