package cloud

import (
	"context"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

type inventoryConnection struct {
	store   inventory.Store
	key     inventory.Key
	binding identity.CloudAccountBinding
	claim   inventory.Claim
}

type connectReader func(context.Context, inventoryConnection) (inventoryReader, error)

func (c inventoryConnection) beforeRead(region, remote string) func(context.Context, bool) error {
	return c.store.ManualInventoryReadGuard(c.key, c.binding, c.claim, region, remote)
}

func (c inventoryConnection) connect(ctx context.Context, connect connectReader) (inventoryReader, error) {
	client, err := connect(ctx, c)
	if err != nil {
		return nil, err
	}
	if c.binding.RemoteIdentity != "" && c.binding.RemoteIdentity != client.Identity() {
		return nil, errors.New("provider account identity changed")
	}
	return client, nil
}

func (c inventoryConnection) scan(ctx context.Context, connect connectReader) error {
	claim, err := c.store.ClaimWithCredentialRevision(ctx, c.key, 10*time.Minute, c.binding.Revision)
	if err != nil {
		return inventory.ErrUnavailable
	}
	c.claim = claim
	client, err := c.connect(ctx, connect)
	if err != nil {
		if releaseErr := yieldInventoryClaim(ctx, c.store, claim); releaseErr != nil {
			return errors.Join(err, releaseErr)
		}
		return err
	}
	return ScanInventoryPages(ctx, c.store, claim, client)
}

func yieldInventoryClaim(ctx context.Context, store inventory.Store, claim inventory.Claim) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := store.Yield(cleanup, claim); err != nil {
		return errors.New("inventory lease could not be yielded")
	}
	return nil
}
