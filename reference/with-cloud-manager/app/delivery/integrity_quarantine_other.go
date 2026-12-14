//go:build !linux && !darwin

package delivery

import "os"

func singleQuarantineLink(os.FileInfo) bool { return false }

func quarantineOperatorOwns(os.FileInfo) bool { return false }
