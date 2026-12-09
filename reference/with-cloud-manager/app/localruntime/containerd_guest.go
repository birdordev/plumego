package localruntime

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

const containerdCommandBudget = 2 << 20

func (c containerdSource) guestCommand(ctx context.Context, verb, stdin string, args ...string) ([]byte, error) {
	return c.guestOutput(ctx, containerdCommandBudget, false, verb, stdin, args...)
}

func (c containerdSource) guestOutput(ctx context.Context, limit int, includeStderr bool, verb, stdin string, args ...string) ([]byte, error) {
	if !c.valid() {
		return nil, errConfig
	}
	env, err := vmCommandEnv(vmSource{ManagedHome: c.Home}, "colima-profile")
	if err != nil {
		return nil, err
	}
	flags := []string{verb, "--profile", c.Profile, "--"}
	if verb == "nerdctl" {
		flags = append(flags, "--address", "/run/containerd/containerd.sock", "--namespace", c.Namespace)
	}
	cmd := exec.CommandContext(ctx, c.Binary, append(flags, args...)...)
	cmd.Env = env
	cmd.WaitDelay = time.Second
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	output := limitedOutput{left: limit}
	cmd.Stdout = &output
	if includeStderr {
		cmd.Stderr = &output
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errObservation
	}
	return output.Bytes(), nil
}

func (c containerdSource) verifyGuest(ctx context.Context) error {
	raw, err := c.guestCommand(ctx, "ssh", "", "/bin/cat", "/etc/machine-id")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(raw)) != c.MachineID {
		return errObservation
	}
	return nil
}
