package provider

import "context"

// BucketACL describes the widest grant in a bucket ACL. It represents that ACL only.
type BucketACL string

const (
	BucketACLRestricted BucketACL = "no_public_grant"
	BucketACLRead       BucketACL = "public_read"
	BucketACLWrite      BucketACL = "public_write"
	BucketACLAdmin      BucketACL = "public_admin"
)

func (s BucketACL) Valid() bool {
	switch s {
	case BucketACLRestricted, BucketACLRead, BucketACLWrite, BucketACLAdmin:
		return true
	}
	return false
}

type BucketACLReader interface {
	ReadBucketACL(context.Context, Scope, string, string) (BucketACL, error)
}
