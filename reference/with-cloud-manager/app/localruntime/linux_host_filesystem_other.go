//go:build !linux

package localruntime

func hostFilesystemProbe(string) *HostFilesystem {
	return nil
}
