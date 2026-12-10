//go:build !linux && !darwin

package delivery

import (
	"errors"
	"os"
)

func workspaceRangeStat(os.FileInfo) (string, string) { return "", "" }

func detectWorkspaceMount(*os.File) (workspaceBoundary, error) {
	return "", errors.ErrUnsupported
}
