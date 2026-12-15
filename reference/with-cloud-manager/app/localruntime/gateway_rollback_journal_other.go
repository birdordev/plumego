//go:build !linux

package localruntime

import "os"

func protectedGatewayJournal(*os.Root) bool {
	return false
}

func gatewayJournalRootOwned(os.FileInfo) bool {
	return false
}
