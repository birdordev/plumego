package provider

import "context"

// BucketPublicAccessBlock is the configuration reported at bucket scope.
type BucketPublicAccessBlock string

const (
	BucketPublicAccessBlockEnabled  BucketPublicAccessBlock = "enabled"
	BucketPublicAccessBlockPartial  BucketPublicAccessBlock = "partial"
	BucketPublicAccessBlockDisabled BucketPublicAccessBlock = "disabled"
)

func (s BucketPublicAccessBlock) Valid() bool {
	return s == BucketPublicAccessBlockEnabled || s == BucketPublicAccessBlockPartial || s == BucketPublicAccessBlockDisabled
}

func SupportsBucketPublicAccessBlock(vendor string) bool {
	return vendor == AlibabaECS || vendor == HuaweiECS
}

type BucketPublicAccessBlockReader interface {
	ReadBucketPublicAccessBlock(context.Context, Scope, string, string) (BucketPublicAccessBlock, error)
}
