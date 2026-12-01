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
)

const InstancePowerManagementRoute = AssetsRoute + "/instances/:asset/power-management"
const PowerManagementInputLimit = 1024

func InstancePowerManagementHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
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
		target := inventory.InstancePowerTarget{Account: query.Account, Region: query.Region, ID: query.ID}
		report, err := handlePowerManagement(ctx, r, store, token, scope, target)
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(report.Revision, 10)))
		if err := contract.WriteResponse(w, r, http.StatusOK, report, nil); err != nil {
			logger.Warn("instance power management response write failed", plumelog.Fields{})
		}
	})
}

func handlePowerManagement(ctx context.Context, r *http.Request, store inventory.Store, token string,
	scope identity.Scope, target inventory.InstancePowerTarget) (inventory.PowerManagement, error) {
	if r.Method != http.MethodPut {
		return store.InstancePowerManagement(ctx, token, scope, target)
	}
	revision, ok := transport.MinimumAccountRevision(r, 0)
	if !ok {
		return inventory.PowerManagement{}, identity.ErrAccountStale
	}
	var input inventory.PowerManagementInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: PowerManagementInputLimit}); err != nil {
		return inventory.PowerManagement{}, err
	}
	return store.SetInstancePowerManagement(ctx, token, scope, target, revision, input)
}
