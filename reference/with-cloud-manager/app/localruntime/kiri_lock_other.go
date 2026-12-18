//go:build !linux && !darwin

package localruntime

import "os"

func lockKiriJournal(string) (*os.File, error) { return nil, errJournal }
