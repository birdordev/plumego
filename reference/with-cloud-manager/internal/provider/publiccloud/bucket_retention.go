package publiccloud

import (
	"context"
	"io"
	"net/http"

	"with-cloud-manager/internal/provider"
)

const bucketObjectLockQuery = "object-lock"
const bucketObjectLockAction = "GetBucketObjectLockConfiguration"

type bucketRetentionRequest struct {
	query         string
	action        string
	missing       string
	missingStatus int
}

func (c *Client) ReadBucketRetention(ctx context.Context, scope provider.Scope, id, region string) (provider.BucketRetention, error) {
	return readBucketSetting(ctx, c, scope, id, region, c.readBucketRetention)
}

func (c *Client) ReadBucketRetentionBatch(ctx context.Context, scope provider.Scope, targets []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketRetention], error) {
	return readBucketSettingBatch(ctx, c, scope, targets, c.readBucketRetention)
}

func (c *Client) readBucketRetention(ctx context.Context, bucket, region string) (provider.BucketRetention, error) {
	switch c.name {
	case provider.TencentCVM:
		return c.fetchBucketRetention(ctx, bucket, region,
			bucketRetentionRequest{bucketObjectLockQuery, bucketObjectLockAction, "NoSuchObjectLockConfiguration", http.StatusNotFound}, decodeBucketObjectLock)
	case provider.HuaweiECS:
		return c.fetchBucketRetention(ctx, bucket, region,
			bucketRetentionRequest{bucketObjectLockQuery, bucketObjectLockAction, "InvalidRequest", http.StatusBadRequest}, decodeBucketObjectLock)
	case provider.AlibabaECS:
		bucketWorm, err := c.fetchBucketRetention(ctx, bucket, region,
			bucketRetentionRequest{"worm", "", "NoSuchWORMConfiguration", http.StatusNotFound}, decodeOSSBucketWorm)
		if err != nil || bucketWorm.State != provider.BucketRetentionUnconfigured {
			return bucketWorm, err
		}
		return c.fetchBucketRetention(ctx, bucket, region,
			bucketRetentionRequest{"objectWorm", "", "NoSuchObjectWormConfiguration", http.StatusNotFound}, decodeOSSObjectWorm)
	default:
		return provider.BucketRetention{}, &provider.Failure{Kind: provider.Unsupported}
	}
}

func (c *Client) fetchBucketRetention(ctx context.Context, bucket, region string, endpoint bucketRetentionRequest,
	decode func(io.Reader) (provider.BucketRetention, error),
) (provider.BucketRetention, error) {
	req, err := c.bucketSettingRequest(ctx, http.MethodGet, bucket, region, endpoint.query, endpoint.action, nil)
	if err != nil {
		return provider.BucketRetention{}, err
	}
	res, err := c.openObjectStorageXML(req)
	if err != nil {
		return provider.BucketRetention{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusOK {
		return decode(res.Body)
	}
	if res.StatusCode == endpoint.missingStatus {
		code, err := readObjectStorageErrorCode(res.Body)
		if err != nil {
			return provider.BucketRetention{}, err
		}
		if code == endpoint.missing {
			return provider.BucketRetention{State: provider.BucketRetentionUnconfigured}, nil
		}
	}
	return provider.BucketRetention{}, c.httpFailure(res)
}
