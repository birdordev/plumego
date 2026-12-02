package publiccloud

import (
	"context"
	"strings"
	"unicode"

	"with-cloud-manager/internal/provider"
)

func (c *Client) PrepareCacheRecovery(ctx context.Context, scope provider.Scope, spec provider.CacheRecovery, token string) (func(context.Context) (provider.LaunchReceipt, error), error) {
	switch c.name {
	case provider.TencentCVM:
		return c.prepareTencentCacheRecovery(ctx, scope, spec, token)
	case provider.AlibabaECS:
		return c.prepareAlibabaCacheRecovery(ctx, scope, spec, token)
	case provider.HuaweiECS:
		return c.prepareHuaweiCacheRecovery(ctx, scope, spec, token)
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
	case provider.HuaweiECS:
		return c.observeHuaweiCacheRecovery(ctx, scope, spec, token, receipt)
	default:
		return provider.Object{}, &provider.Failure{Kind: provider.Unsupported}
	}
}

func validCacheRecoveryPassword(password string) bool {
	if len(password) < 8 || len(password) > 32 {
		return false
	}
	var upper, lower, digit, special int
	for _, r := range password {
		switch {
		case r <= unicode.MaxASCII && unicode.IsUpper(r):
			upper = 1
		case r <= unicode.MaxASCII && unicode.IsLower(r):
			lower = 1
		case r >= '0' && r <= '9':
			digit = 1
		case strings.ContainsRune("!@#$%^&*()_+-=", r):
			special = 1
		default:
			return false
		}
	}
	return upper+lower+digit+special >= 3
}
