//go:build !linux && !darwin

package executil

import "os/exec"

// Keep CommandContext's direct cancellation and the bounded pipe wait.
func isolateGate(_ *exec.Cmd) {}
