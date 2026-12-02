package publiccloud

import (
	"context"
	"net/http"

	"with-cloud-manager/internal/provider"
)

const bucketPublicAccessBlockWriteAction = "PutBucketPublicAccessBlock"

func (c *Client) PrepareBucketPublicAccessBlockEnable(ctx context.Context, scope provider.Scope, id, location string,
	current provider.BucketPublicAccessBlock) (func(context.Context) (string, error), error) {
	if !c.profile.AllowBucketPublicAccessBlockEnable || !current.CanEnable(c.name) {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	settings := "<BlockPublicAccess>true</BlockPublicAccess>"
	if c.name == provider.HuaweiECS {
		settings = "<BlockPublicAcls>true</BlockPublicAcls><IgnorePublicAcls>true</IgnorePublicAcls>" +
			"<BlockPublicPolicy>true</BlockPublicPolicy><RestrictPublicBuckets>true</RestrictPublicBuckets>"
	}
	body := "<PublicAccessBlockConfiguration>" + settings + "</PublicAccessBlockConfiguration>"
	return prepareBucketSetting(ctx, c, scope, id, location, current, c.getBucketPublicAccessBlock,
		bucketPublicAccessBlockQuery, bucketPublicAccessBlockAction, bucketPublicAccessBlockWriteAction, []byte(body), http.StatusOK)
}
