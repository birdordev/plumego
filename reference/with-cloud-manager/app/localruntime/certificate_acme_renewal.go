package localruntime

import (
	"context"
	"time"

	"with-cloud-manager/app/delivery"
)

func reconcileSiteACMEIngress(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := delivery.ReconcileGatewayACMEIngress(ctx, path)
	return err
}
