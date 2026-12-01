package assets

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const ManagementTakeoverRoute = AssetManagementRoute + "/takeover"

func ManagementTakeoverHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		query, err := loadBalancerConfigurationQuery(r)
		if err != nil {
			transport.WriteAccountError(w, r, identity.ErrAccountInvalid, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		scope := identity.Scope{Tenant: query.Tenant, Project: query.Project}
		target := inventory.AssetManagementTarget{Account: query.Account, Region: query.Region, ID: query.ID, Kind: provider.Kind(router.Param(r, "kind"))}
		result, status, err := handleManagementTakeover(ctx, r, store, token, scope, target)
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, status, result, nil); err != nil {
			logger.Warn("management takeover response write failed", plumelog.Fields{})
		}
	})
}

func handleManagementTakeover(ctx context.Context, r *http.Request, store inventory.Store, token string,
	scope identity.Scope, target inventory.AssetManagementTarget) (any, int, error) {
	options := contract.JSONRequestOptions{MaxBytes: AssetManagementInputLimit}
	switch r.Method {
	case http.MethodPost:
		revision, ok := transport.MinimumAccountRevision(r, 0)
		if !ok {
			return nil, 0, identity.ErrAccountStale
		}
		var input inventory.PowerManagementInput
		if err := contract.DecodeUniqueJSONRequest(r, &input, options); err != nil {
			return nil, 0, err
		}
		result, err := store.RequestManagementTakeover(ctx, token, scope, target, revision, input)
		return result, http.StatusAccepted, err
	case http.MethodPatch:
		var input inventory.ManagementTakeoverReview
		if err := contract.DecodeUniqueJSONRequest(r, &input, options); err != nil {
			return nil, 0, err
		}
		result, err := store.ReviewManagementTakeover(ctx, token, scope, target, input)
		return result, http.StatusOK, err
	default:
		result, err := store.PendingManagementTakeover(ctx, token, scope, target)
		return struct {
			Pending *inventory.ManagementTakeover `json:"pending"`
		}{Pending: result}, http.StatusOK, err
	}
}

func writeManagementError(w http.ResponseWriter, r *http.Request, err error, logger plumelog.StructuredLogger) {
	if errors.Is(err, inventory.ErrManagementTakeoverRequired) {
		err = contract.NewErrorBuilder().Type(contract.TypeConflict).Code("management_takeover_required").
			Message("restoring platform write authority requires independent takeover approval").Build()
	}
	transport.WriteAccountError(w, r, err, logger)
}
