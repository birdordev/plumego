//go:build !linux && !darwin

package localruntime

import "os"

func openTrafficFile(string) (*os.File, error) { return nil, errObservation }

func trafficFileID(os.FileInfo) string { return "" }
