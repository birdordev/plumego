//go:build !linux && !darwin

package delivery

import (
	"errors"
	"os"
)

func renameWorkspaceDirectory(*os.Root, string, *os.Root, string) (bool, error) {
	return false, errors.ErrUnsupported
}
