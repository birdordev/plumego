package assets

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const VolumeManagementRoute = AssetsRoute + "/volumes/:asset/management"
const VolumeManagementInputLimit = 1024

func VolumeManagementHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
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
		target := inventory.AssetManagementTarget{Account: query.Account, Region: query.Region, ID: query.ID, Kind: provider.Volume}
		report, err := handleVolumeManagement(ctx, r, store, token, scope, target)
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(report.Revision, 10)))
		if err := contract.WriteResponse(w, r, http.StatusOK, report, nil); err != nil {
			logger.Warn("volume management response write failed", plumelog.Fields{})
		}
	})
}

func handleVolumeManagement(ctx context.Context, r *http.Request, store inventory.Store, token string,
	scope identity.Scope, target inventory.AssetManagementTarget) (inventory.ManagementMode, error) {
	if r.Method != http.MethodPut {
		return store.AssetManagement(ctx, token, scope, target)
	}
	revision, ok := transport.MinimumAccountRevision(r, 0)
	if !ok {
		return inventory.ManagementMode{}, identity.ErrAccountStale
	}
	var input inventory.ManagementModeInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: VolumeManagementInputLimit}); err != nil {
		return inventory.ManagementMode{}, err
	}
	return store.SetAssetManagement(ctx, token, scope, target, revision, input)
}
