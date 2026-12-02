package publiccloud

import (
	"context"

	"with-cloud-manager/internal/provider"
)

func (c *Client) PrepareCacheRecovery(ctx context.Context, scope provider.Scope, spec provider.CacheRecovery, token string) (func(context.Context) (provider.LaunchReceipt, error), error) {
	switch c.name {
	case provider.TencentCVM:
		return c.prepareTencentCacheRecovery(ctx, scope, spec, token)
	case provider.AlibabaECS:
		return c.prepareAlibabaCacheRecovery(ctx, scope, spec, token)
	default:
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
}

func (c *Client) ObserveCacheRecovery(ctx context.Context, scope provider.Scope, spec provider.CacheRecovery, token string, receipt provider.LaunchReceipt) (provider.Object, error) {
	switch c.name {
	case provider.TencentCVM:
		return c.observeTencentCacheRecovery(ctx, scope, spec, token, receipt)
	case provider.AlibabaECS:
		return c.observeAlibabaCacheRecovery(ctx, scope, spec, token, receipt)
	default:
		return provider.Object{}, &provider.Failure{Kind: provider.Unsupported}
	}
}
