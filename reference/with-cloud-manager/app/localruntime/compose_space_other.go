//go:build !linux && !darwin

package localruntime

import "errors"

func availableBytes(string) (uint64, error) {
	return 0, errors.New("filesystem capacity is unavailable on this platform")
}
