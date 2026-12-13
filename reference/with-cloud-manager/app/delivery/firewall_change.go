package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var errFirewallChange = errors.New("managed firewall change could not be verified")

type FirewallGuard struct {
	StateDir        string `json:"state_dir"`
	SystemdRun      string `json:"systemd_run"`
	Namespace       string `json:"network_namespace,omitempty"`
	RollbackSeconds int    `json:"rollback_seconds"`
}

type FirewallChange struct {
	Attempt        string    `json:"attempt"`
	OperationID    string    `json:"operation_id,omitempty"`
	PlanSHA256     string    `json:"plan_sha256"`
	BaselineSHA256 string    `json:"baseline_sha256"`
	AppliedSHA256  string    `json:"applied_sha256,omitempty"`
	State          string    `json:"state"`
	Deadline       time.Time `json:"deadline"`
}

type firewallJournal struct {
	FirewallChange
	HostID     string `json:"host_id"`
	NFT        string `json:"nft"`
	Namespace  string `json:"namespace"`
	UndoBatch  string `json:"undo_batch"`
	UndoSHA256 string `json:"undo_sha256"`
}

type armFirewallRollback func(context.Context, string, string, time.Duration) error

type firewallWriteApproval struct {
	id        string
	authorize func(context.Context) error
}

func ApplyFirewallChange(ctx context.Context, profilePath, guardPath, approved, executable string) (FirewallChange, error) {
	var guard FirewallGuard
	if err := DecodeFile(guardPath, &guard); err != nil {
		return FirewallChange{}, err
	}
	p, err := loadFirewall(profilePath)
	if err != nil {
		return FirewallChange{}, err
	}
	return p.applyGuardedFirewall(ctx, guard, approved, executable, firewallWriteApproval{})
}

func (p FirewallProfile) applyGuardedFirewall(ctx context.Context, guard FirewallGuard, approved, executable string, permit firewallWriteApproval) (FirewallChange, error) {
	if !validUnitPath(guard.SystemdRun) || !validUnitPath(guard.StateDir) || !validUnitPath(executable) ||
		guard.RollbackSeconds < 30 || guard.RollbackSeconds > 300 {
		return FirewallChange{}, errFirewallChange
	}
	for _, binary := range []string{guard.SystemdRun, executable} {
		info, err := os.Lstat(binary)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Mode().Perm()&0111 == 0 {
			return FirewallChange{}, errFirewallChange
		}
	}
	if err := checkFirewallNamespace(guard.Namespace); err != nil {
		return FirewallChange{}, err
	}
	arm := func(ctx context.Context, dir, attempt string, delay time.Duration) error {
		args := []string{"--unit=plumego-firewall-" + strings.ToLower(attempt),
			"--on-active=" + strconv.Itoa(int(delay/time.Second)) + "s", "--timer-property=AccuracySec=1s", "--service-type=exec",
			"--property=Restart=on-failure", "--property=RestartSec=5s"}
		if guard.Namespace != "" {
			args = append(args, "--property=NetworkNamespacePath="+guard.Namespace)
		}
		args = append(args, "--", executable, "firewall-rollback", "-firewall-state", dir, "-id", attempt)
		cmd := exec.CommandContext(ctx, guard.SystemdRun, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
		if err := cmd.Run(); err != nil {
			return errors.New("cannot arm the independent firewall rollback timer")
		}
		return nil
	}
	return p.applyFirewallChange(ctx, guard.StateDir, approved, time.Duration(guard.RollbackSeconds)*time.Second, arm, permit)
}

func checkFirewallNamespace(path string) error {
	if path == "" {
		path = "/proc/1/ns/net"
	} else if filepath.Dir(path) != "/run/netns" || !identifier(filepath.Base(path)) {
		return errFirewallChange
	}
	self, err := os.Stat("/proc/self/ns/net")
	desired, targetErr := os.Stat(path)
	if err != nil || targetErr != nil || !os.SameFile(self, desired) {
		return errors.New("firewall timer and apply process must share the same network namespace")
	}
	return nil
}

func (p FirewallProfile) applyFirewallChange(ctx context.Context, location, approved string, delay time.Duration,
	arm armFirewallRollback, permit firewallWriteApproval,
) (FirewallChange, error) {
	if !hexDigestPattern.MatchString(approved) || arm == nil || delay <= 0 {
		return FirewallChange{}, errFirewallChange
	}
	namespace, err := os.Readlink("/proc/self/ns/net")
	if err != nil || !firewallNamespacePattern.MatchString(namespace) {
		return FirewallChange{}, errFirewallChange
	}
	ctx, cancel := context.WithTimeout(ctx, 26*time.Second)
	defer cancel()
	root, lock, err := lockDeliveryDirectory(ctx, location, errFirewallChange)
	if err != nil {
		return FirewallChange{}, err
	}
	defer func() { _ = errors.Join(lock.Close(), root.Close()) }()
	previous, err := readFirewallJournal(root)
	if err == nil && previous.State == "pending" {
		return FirewallChange{}, errors.New("a managed firewall change is awaiting confirmation or rollback")
	}
	if err == nil && permit.id != "" && previous.OperationID == permit.id {
		return FirewallChange{}, errFirewallChange
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return FirewallChange{}, err
	}
	preview, candidate, err := p.previewFirewall(ctx)
	if err != nil || preview.PlanSHA256 != approved {
		return FirewallChange{}, errFirewallChange
	}
	undo, err := p.firewallUndo(ctx, preview.BaselineSHA256)
	if err != nil {
		return FirewallChange{}, err
	}
	if permit.id != "" {
		if !identifier(permit.id) || permit.authorize == nil {
			return FirewallChange{}, errFirewallChange
		}
		if err := permit.authorize(ctx); err != nil {
			return FirewallChange{}, errors.Join(errFirewallChange, err)
		}
	}
	ticket := firewallJournal{FirewallChange: FirewallChange{Attempt: rand.Text(), OperationID: permit.id, PlanSHA256: approved,
		BaselineSHA256: preview.BaselineSHA256, State: "pending", Deadline: time.Now().UTC().Add(delay)},
		HostID: p.HostID, NFT: p.NFT, Namespace: namespace, UndoBatch: undo, UndoSHA256: sum([]byte(undo))}
	if err := writeFirewallJournal(root, ticket); err != nil {
		return FirewallChange{}, err
	}
	if err := arm(ctx, location, ticket.Attempt, delay); err != nil {
		ticket.State = "aborted"
		return ticket.FirewallChange, errors.Join(err, writeFirewallJournal(root, ticket))
	}
	if _, err := p.checkFirewallRevision(ctx, preview.BaselineSHA256); err != nil {
		return ticket.FirewallChange, err
	}
	if permit.id != "" {
		if err := permit.authorize(ctx); err != nil {
			return ticket.FirewallChange, errors.Join(errFirewallChange, err)
		}
	}
	marked := strings.Replace(candidate, fmt.Sprintf("%q", firewallOwner), fmt.Sprintf("%q", ticket.owner()), 1)
	if err := p.firewallTransaction(ctx, marked, false); err != nil {
		return ticket.FirewallChange, err
	}
	current, err := p.readFirewall(ctx)
	if err != nil || current.owner != ticket.owner() {
		return ticket.FirewallChange, errFirewallChange
	}
	ticket.AppliedSHA256, err = current.fingerprint()
	if err != nil {
		return ticket.FirewallChange, err
	}
	return ticket.FirewallChange, writeFirewallJournal(root, ticket)
}

func (j firewallJournal) owner() string { return firewallOwner + ":" + j.Attempt }

func (p FirewallProfile) checkFirewallRevision(ctx context.Context, expected string) (firewallState, error) {
	state, err := p.readFirewall(ctx)
	if err != nil {
		return firewallState{}, err
	}
	revision, err := state.fingerprint()
	if err != nil || revision != expected {
		return firewallState{}, errFirewallChange
	}
	return state, nil
}

func (p FirewallProfile) firewallUndo(ctx context.Context, expected string) (string, error) {
	current, err := p.checkFirewallRevision(ctx, expected)
	if err != nil {
		return "", err
	}
	batch := fmt.Sprintf("destroy table inet %s\n", firewallTable)
	if len(current.baseline) > 0 {
		if !isFirewallOwner(current.owner) {
			return "", errFirewallChange
		}
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := p.nft(readCtx, "--stateless", "list", "table", "inet", firewallTable)
		pipe, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return "", errFirewallChange
		}
		raw, readErr := io.ReadAll(io.LimitReader(pipe, limitRuleset+1))
		if readErr != nil || len(raw) == 0 || len(raw) > limitRuleset {
			cancel()
		}
		if err := cmd.Wait(); err != nil || readErr != nil || len(raw) == 0 || len(raw) > limitRuleset {
			return "", errFirewallChange
		}
		batch += string(raw)
	}
	if err := p.firewallTransaction(ctx, batch, true); err != nil {
		return "", err
	}
	if _, err := p.checkFirewallRevision(ctx, expected); err != nil {
		return "", err
	}
	return batch, nil
}
