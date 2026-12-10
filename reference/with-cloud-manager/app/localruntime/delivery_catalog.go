package localruntime

import (
	"context"
	"net/http"

	"with-cloud-manager/app/delivery"
)

const deliveryCatalogRoute = connectorRoute + "/delivery-catalog"

type DeliveryCatalog struct {
	Templates  []delivery.Template `json:"templates"`
	Compose    bool                `json:"compose"`
	Kubernetes bool                `json:"kubernetes"`
	Linux      bool                `json:"linux"`
	Status     string              `json:"status"`
}

func getDeliveryCatalog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	snapshot, err := store.Get(ctx, req.token, req.scope, req.id)
	if err != nil {
		return nil, err
	}
	result := DeliveryCatalog{Templates: delivery.Catalog(), Status: snapshot.Status}
	for _, item := range snapshot.Resources {
		switch item.Kind {
		case "docker-engine":
			result.Compose = true
		case "kubernetes-cluster":
			result.Kubernetes = true
		case "linux-host":
			result.Linux = true
		}
	}
	return result, nil
}
