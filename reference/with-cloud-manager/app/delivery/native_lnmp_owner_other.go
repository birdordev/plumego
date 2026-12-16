//go:build !linux

package delivery

import "os"

func lnmpRootOwned(os.FileInfo) bool { return false }

func lnmpDirectoryIdentity(os.FileInfo, int) string { return "" }
