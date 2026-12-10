//go:build !linux && !darwin

package delivery

import "os"

func openWorkspaceReadOnly(*os.Root, string) (*os.File, error) {
	return nil, errSiteFiles
}
