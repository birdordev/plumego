package assets

import (
	"context"
	"net/http"

	plumelog "github.com/birdordev/plumego/log"

	"with-cloud-manager/internal/inventory"
)

const ManagementTakeoverQueueRoute = "/v1/tenants/:tenant/projects/:project/management-takeovers"

func ManagementTakeoverQueueHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return managementTakeoverReadHandler(logger, func(ctx context.Context, r *http.Request, token string) (any, error) {
		query, err := assetQuery(r, false)
		if err != nil {
			return nil, err
		}
		return store.ListPendingTakeovers(ctx, token, query)
	})
}
