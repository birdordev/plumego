package publiccloud

import (
	"errors"

	"with-cloud-manager/internal/provider"
)

type identityMismatch struct {
	observed string
}

func (e *identityMismatch) Error() string {
	return e.Unwrap().Error()
}

func (e *identityMismatch) Unwrap() error {
	return &provider.Failure{Kind: provider.Unauthorized}
}

// IsObservedIdentityMismatch 只认可厂商成功返回的具体身份。
func IsObservedIdentityMismatch(err error, expectedObservedIdentity string) bool {
	var mismatch *identityMismatch
	return expectedObservedIdentity != "" && errors.As(err, &mismatch) && mismatch.observed == expectedObservedIdentity
}
