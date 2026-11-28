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

const InstanceDesiredPowerRoute = AssetsRoute + "/instances/:asset/desired-power"
const InstancePowerDriftRoute = AssetsRoute + "/instances/power-drift"
const DesiredPowerInputLimit = 1024

func InstanceDesiredPowerHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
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
		report, err := handleDesiredPower(ctx, r, store, token, scope, target)
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(report.Spec.Revision, 10)))
		if err := contract.WriteResponse(w, r, http.StatusOK, report, nil); err != nil {
			logger.Warn("desired instance power response write failed", plumelog.Fields{})
		}
	})
}

func handleDesiredPower(ctx context.Context, r *http.Request, store inventory.Store, token string,
	scope identity.Scope, target inventory.InstancePowerTarget) (inventory.InstancePowerReport, error) {
	if r.Method != http.MethodPut {
		return store.DesiredInstancePower(ctx, token, scope, target)
	}
	revision, ok := transport.MinimumAccountRevision(r, 0)
	if !ok {
		return inventory.InstancePowerReport{}, identity.ErrAccountStale
	}
	var input inventory.DesiredPowerInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: DesiredPowerInputLimit}); err != nil {
		return inventory.InstancePowerReport{}, err
	}
	return store.SetDesiredInstancePower(ctx, token, scope, target, revision, input)
}
