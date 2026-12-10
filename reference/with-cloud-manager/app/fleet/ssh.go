package fleet

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Remote interface {
	Run(context.Context, Node, string, []string, io.Reader) ([]byte, error)
}

type SSH struct {
	user       string
	knownHosts string
}

func NewSSH(user, knownHosts string) (SSH, error) {
	if !sshUserPattern.MatchString(user) || !filepath.IsAbs(knownHosts) || strings.ContainsAny(knownHosts, " \t\n\r%\"'") {
		return SSH{}, errors.New("absolute pinned SSH known_hosts file required")
	}
	info, err := os.Lstat(knownHosts)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() == 0 {
		return SSH{}, errors.New("invalid pinned SSH known_hosts file")
	}
	return SSH{user: user, knownHosts: knownHosts}, nil
}

func (s SSH) Run(ctx context.Context, node Node, script string, arguments []string, input io.Reader) ([]byte, error) {
	address, err := netip.ParseAddr(node.Address)
	if err != nil || !address.Is4() || !labelPattern.MatchString(node.Name) {
		return nil, errors.New("invalid SSH target")
	}
	command := "sudo -n /bin/sh -c " + shellQuote(script) + " k3s-fleet"
	for _, arg := range arguments {
		command += " " + shellQuote(arg)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "ConnectTimeout=7",
		"-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=2", "-o", "StrictHostKeyChecking=yes",
		"-o", "GlobalKnownHostsFile=/dev/null", "-o", "UserKnownHostsFile="+s.knownHosts,
		"-o", "PasswordAuthentication=no", "-o", "KbdInteractiveAuthentication=no", "-o", "ForwardAgent=no",
		"-o", "ClearAllForwardings=yes", "-o", "UpdateHostKeys=no", "-T", s.user+"@"+node.Address, command)
	cmd.Stdin = input
	var stdout boundedOutput
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("remote check or action failed on %s", node.Name)
	}
	return stdout.Bytes(), nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

type boundedOutput struct{ bytes.Buffer }

func (b *boundedOutput) Write(data []byte) (int, error) {
	if b.Len()+len(data) > 4<<20 {
		return 0, errors.New("remote response exceeds limit")
	}
	return b.Buffer.Write(data)
}
