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
const codeManagementTakeoverRequired = "management_takeover_required"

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
		result, err := handleManagementTakeover(ctx, r, store, token, scope, target)
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		if r.Method == http.MethodPost {
			err = contract.WriteResponse(w, r, http.StatusAccepted, result, nil)
		} else {
			err = contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}
		if err != nil {
			logger.Warn("management takeover response write failed", plumelog.Fields{})
		}
	})
}

func handleManagementTakeover(ctx context.Context, r *http.Request, store inventory.Store, token string,
	scope identity.Scope, target inventory.AssetManagementTarget) (any, error) {
	options := contract.JSONRequestOptions{MaxBytes: AssetManagementInputLimit}
	switch r.Method {
	case http.MethodPost:
		revision, ok := transport.MinimumAccountRevision(r, 0)
		if !ok {
			return nil, identity.ErrAccountStale
		}
		var input inventory.PowerManagementInput
		if err := contract.DecodeUniqueJSONRequest(r, &input, options); err != nil {
			return nil, err
		}
		return store.RequestManagementTakeover(ctx, token, scope, target, revision, input)
	case http.MethodPatch:
		var input inventory.ManagementTakeoverReview
		if err := contract.DecodeUniqueJSONRequest(r, &input, options); err != nil {
			return nil, err
		}
		return store.ReviewManagementTakeover(ctx, token, scope, target, input)
	default:
		result, err := store.PendingManagementTakeover(ctx, token, scope, target)
		return struct {
			Pending *inventory.ManagementTakeover `json:"pending"`
		}{Pending: result}, err
	}
}

func writeManagementError(w http.ResponseWriter, r *http.Request, err error, logger plumelog.StructuredLogger) {
	if errors.Is(err, inventory.ErrManagementTakeoverRequired) {
		err = contract.NewErrorBuilder().Type(contract.TypeConflict).Code(codeManagementTakeoverRequired).
			Message("restoring platform write authority requires independent takeover approval").Build()
	}
	transport.WriteAccountError(w, r, err, logger)
}
