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

func (s BucketPublicAccessBlock) CanEnable(vendor string) bool {
	return (s == BucketPublicAccessBlockDisabled && SupportsBucketPublicAccessBlock(vendor)) ||
		(s == BucketPublicAccessBlockPartial && vendor == HuaweiECS)
}

type BucketPublicAccessBlockOperator interface {
	BucketPublicAccessBlockReader
	PrepareBucketPublicAccessBlockEnable(context.Context, Scope, string, string, BucketPublicAccessBlock) (func(context.Context) (string, error), error)
}
