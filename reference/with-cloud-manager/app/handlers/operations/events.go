package operationhttp

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func OperationEventsHandler(store operations.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, authenticated := transport.RequestCredential(r)
		if !authenticated {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		cursor, limit, err := eventQuery(r.URL.RawQuery)
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		value, err := store.Events(ctx, token, scope, router.Param(r, "operation"), cursor, limit)
		if err != nil {
			writeOperationEventError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, value, nil); err != nil {
			logger.Warn("operation events response write failed", plumelog.Fields{})
		}
	})
}

func writeOperationEventError(w http.ResponseWriter, r *http.Request, err error, logger plumelog.StructuredLogger) {
	var conflict *operations.EventCursorConflict
	if errors.Is(err, operations.ErrInvalid) {
		err = identity.ErrAccountInvalid
	} else if errors.As(err, &conflict) {
		err = contract.NewErrorBuilder().Type(contract.TypeConflict).Message(conflict.Error()).Build()
	}
	transport.WriteAccountError(w, r, err, logger)
}

func eventQuery(raw string) (operations.EventCursor, int, error) {
	var cursor operations.EventCursor
	if len(raw) > 1024 {
		return cursor, 0, identity.ErrAccountInvalid
	}
	query, err := url.ParseQuery(raw)
	if err != nil {
		return cursor, 0, identity.ErrAccountInvalid
	}
	limit := 50
	for key, values := range query {
		if len(values) != 1 {
			return operations.EventCursor{}, 0, identity.ErrAccountInvalid
		}
		if key == "after_fingerprint" {
			if !operations.ValidEventCursorFingerprint(values[0]) {
				return operations.EventCursor{}, 0, identity.ErrAccountInvalid
			}
			cursor.Fingerprint = values[0]
			continue
		}
		n, err := strconv.ParseUint(values[0], 10, 63)
		if err != nil {
			return operations.EventCursor{}, 0, identity.ErrAccountInvalid
		}
		switch key {
		case "after":
			cursor.Sequence = int64(n)
		case "limit":
			if n < 1 || n > 100 {
				return operations.EventCursor{}, 0, identity.ErrAccountInvalid
			}
			limit = int(n)
		default:
			return operations.EventCursor{}, 0, identity.ErrAccountInvalid
		}
	}
	return cursor, limit, nil
}
