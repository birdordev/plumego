//go:build !linux && !darwin

package delivery

import (
	"errors"
	"os"
)

func detectWorkspaceMount(*os.File) (workspaceBoundary, error) {
	return "", errors.ErrUnsupported
}
