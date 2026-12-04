package accounts

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider/redfish"
)

const AccountInventoryEventsRoute = AccountsRoute + "/:account/inventory-events"
const AccountNativeInventoryEventsRoute = AccountInventoryEventsRoute + "/native"
const AccountNativeEventInputLimit = 128 << 10
const AccountRedfishInventoryEventsRoute = AccountInventoryEventsRoute + "/redfish"
const AccountRedfishEventInputLimit = 1 << 20
const AccountInventoryEventSourcesRoute = AccountsRoute + "/:account/inventory-event-sources"
const AccountInventoryEventSourceRoute = AccountInventoryEventSourcesRoute + "/:principal"

func InventoryEventsHandler(store controller.Store, logger plumelog.StructuredLogger) http.Handler {
	return inventoryEventHandler(logger, AccountInputLimit, store.SubmitInventoryEvent)
}

func NativeInventoryEventsHandler(store controller.Store, logger plumelog.StructuredLogger) http.Handler {
	return inventoryEventHandler(logger, AccountNativeEventInputLimit, store.SubmitNativeInventoryEvent)
}

func RedfishInventoryEventsHandler(store controller.Store, logger plumelog.StructuredLogger) http.Handler {
	return inventoryEventHandler[redfish.EventDelivery](logger, AccountRedfishEventInputLimit, store.SubmitRedfishInventoryEvents)
}

func inventoryEventHandler[Event, Receipt any](logger plumelog.StructuredLogger, inputLimit int64,
	submit func(context.Context, string, identity.Scope, string, Event) (Receipt, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok || token == "" {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		if r.URL.RawQuery != "" {
			transport.WriteAccountError(w, r, identity.ErrAccountInvalid, logger)
			return
		}
		var event Event
		if err := contract.DecodeUniqueJSONRequest(r, &event, contract.JSONRequestOptions{MaxBytes: inputLimit}); err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		receipt, err := submit(ctx, token, scope, router.Param(r, "account"), event)
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, http.StatusAccepted, receipt, nil); err != nil {
			logger.Warn("inventory event receipt write failed", plumelog.Fields{})
		}
	})
}

func InventoryEventSourcesHandler(store controller.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		account, principal := router.Param(r, "account"), router.Param(r, "principal")
		var result any
		var err error
		if principal == "" {
			var query identity.AccountPageQuery
			query, err = accountPageQuery(r.URL.RawQuery)
			if err == nil {
				result, err = store.ListInventoryEventSources(ctx, token, scope, account, query)
			}
		} else {
			result, err = readInventoryEventSource(ctx, store, token, scope, account, principal, r)
		}
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		if source, ok := result.(controller.InventoryEventSource); ok {
			w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(source.Revision, 10)))
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, result, nil); err != nil {
			logger.Warn("inventory event source response write failed", plumelog.Fields{})
		}
	})
}

func readInventoryEventSource(ctx context.Context, store controller.Store, token string, scope identity.Scope,
	account, principal string, r *http.Request) (controller.InventoryEventSource, error) {
	if r.URL.RawQuery != "" {
		return controller.InventoryEventSource{}, identity.ErrAccountInvalid
	}
	if r.Method != http.MethodPut {
		return store.InventoryEventSource(ctx, token, scope, account, principal)
	}
	revision, ok := transport.MinimumAccountRevision(r, 0)
	if !ok {
		return controller.InventoryEventSource{}, identity.ErrAccountStale
	}
	var input controller.InventoryEventSourceInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: AccountInputLimit}); err != nil {
		return controller.InventoryEventSource{}, err
	}
	return store.SetInventoryEventSource(ctx, token, scope, account, principal, revision, input)
}
