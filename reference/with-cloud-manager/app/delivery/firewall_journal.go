package delivery

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"
)

const firewallJournalName = "firewall-change.json"

func lockFirewallState(ctx context.Context, location string) (*os.Root, *os.File, error) {
	if err := privateDirectory(location); err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(location)
	if err != nil {
		return nil, nil, err
	}
	file, err := root.Open(".")
	if err != nil {
		return nil, nil, errors.Join(err, root.Close())
	}
	info, statErr := file.Stat()
	current, pathErr := os.Lstat(location)
	if statErr != nil || pathErr != nil || !os.SameFile(info, current) || current.Mode().Perm()&0077 != 0 {
		return nil, nil, errors.Join(errFirewallChange, file.Close(), root.Close())
	}
	if err := waitForDeliveryLock(ctx, file); err != nil {
		return nil, nil, errors.Join(err, file.Close(), root.Close())
	}
	return root, file, nil
}

func readFirewallJournal(root *os.Root) (firewallJournal, error) {
	var journal firewallJournal
	info, err := root.Lstat(firewallJournalName)
	if err != nil {
		return journal, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return journal, errFirewallChange
	}
	file, err := openWorkspaceReadOnly(root, firewallJournalName)
	if err != nil {
		return journal, err
	}
	defer func() { _ = file.Close() }()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return journal, errFirewallChange
	}
	const maxJournal = 4 * limitRuleset
	raw, err := io.ReadAll(io.LimitReader(file, maxJournal+1))
	if err != nil || len(raw) > maxJournal || decodeSiteJSON(raw, &journal) != nil || !journal.valid() {
		return firewallJournal{}, errFirewallChange
	}
	return journal, nil
}

func (j firewallJournal) valid() bool {
	switch j.State {
	case "pending", "confirmed", "rolled_back", "aborted":
	default:
		return false
	}
	return firewallAttemptPattern.MatchString(j.Attempt) && hexDigestPattern.MatchString(j.PlanSHA256) &&
		hexDigestPattern.MatchString(j.HostID) && hexDigestPattern.MatchString(j.BaselineSHA256) &&
		(j.AppliedSHA256 == "" || hexDigestPattern.MatchString(j.AppliedSHA256)) &&
		!j.Deadline.IsZero() && safeAbsolute(j.NFT) && firewallNamespacePattern.MatchString(j.Namespace) &&
		j.UndoSHA256 == sum([]byte(j.UndoBatch))
}

func writeFirewallJournal(root *os.Root, journal firewallJournal) error {
	raw, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	staged := ".firewall-change-" + rand.Text()
	if err := publishSiteContent(root, staged, raw); err != nil {
		return err
	}
	defer func() { _ = root.Remove(staged) }()
	if err := root.Rename(staged, firewallJournalName); err != nil {
		return err
	}
	return syncWorkspaceFolder(root)
}

func FirewallChangeStatus(ctx context.Context, location string) (FirewallChange, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	root, lock, err := lockFirewallState(ctx, location)
	if err != nil {
		return FirewallChange{}, err
	}
	defer func() { _ = errors.Join(lock.Close(), root.Close()) }()
	journal, err := readFirewallJournal(root)
	return journal.FirewallChange, err
}

func ConfirmFirewallChange(ctx context.Context, location, attempt, applied string) (FirewallChange, error) {
	if !hexDigestPattern.MatchString(applied) {
		return FirewallChange{}, errFirewallChange
	}
	return finishFirewallChange(ctx, location, attempt, applied, time.Now)
}

func RollbackExpiredFirewallChange(ctx context.Context, location, attempt string) (FirewallChange, error) {
	return finishFirewallChange(ctx, location, attempt, "", time.Now)
}

func finishFirewallChange(ctx context.Context, location, attempt, applied string, now func() time.Time) (FirewallChange, error) {
	if !firewallAttemptPattern.MatchString(attempt) {
		return FirewallChange{}, errFirewallChange
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	root, lock, err := lockFirewallState(ctx, location)
	if err != nil {
		return FirewallChange{}, err
	}
	defer func() { _ = errors.Join(lock.Close(), root.Close()) }()
	journal, err := readFirewallJournal(root)
	if err != nil {
		return FirewallChange{}, err
	}
	if journal.Attempt != attempt {
		if applied == "" {
			return FirewallChange{Attempt: attempt, State: "superseded"}, nil
		}
		return FirewallChange{}, errFirewallChange
	}
	host, err := ServiceHostIdentity()
	namespace, namespaceErr := os.Readlink("/proc/self/ns/net")
	if err != nil || host != journal.HostID || namespaceErr != nil || namespace != journal.Namespace {
		return FirewallChange{}, errFirewallChange
	}
	p := FirewallProfile{HostID: journal.HostID, NFT: journal.NFT}
	if applied != "" {
		err = p.confirmFirewall(ctx, &journal, applied, now)
	} else {
		err = p.rollbackFirewall(ctx, &journal, now())
	}
	if err != nil {
		return journal.FirewallChange, err
	}
	return journal.FirewallChange, writeFirewallJournal(root, journal)
}

func (p FirewallProfile) confirmFirewall(ctx context.Context, journal *firewallJournal, applied string, now func() time.Time) error {
	if journal.AppliedSHA256 != applied || (journal.State != "confirmed" && (journal.State != "pending" || !now().Before(journal.Deadline))) {
		return errFirewallChange
	}
	state, err := p.checkFirewallRevision(ctx, applied)
	if err != nil || state.owner != journal.owner() || journal.State == "pending" && !now().Before(journal.Deadline) {
		return errFirewallChange
	}
	journal.State = "confirmed"
	return nil
}

func (p FirewallProfile) rollbackFirewall(ctx context.Context, journal *firewallJournal, now time.Time) error {
	if journal.State != "pending" {
		return nil
	}
	if now.Before(journal.Deadline) {
		return errors.New("managed firewall rollback deadline has not elapsed")
	}
	actual, err := p.readFirewall(ctx)
	if err != nil {
		return err
	}
	digest, err := actual.fingerprint()
	if err != nil {
		return err
	}
	if digest != journal.BaselineSHA256 {
		if actual.owner != journal.owner() || journal.AppliedSHA256 != "" && journal.AppliedSHA256 != digest {
			return errors.New("managed firewall has changed outside the pending transaction")
		}
		if err := p.firewallTransaction(ctx, journal.UndoBatch, false); err != nil {
			return err
		}
		if _, err := p.checkFirewallRevision(ctx, journal.BaselineSHA256); err != nil {
			return err
		}
	}
	journal.State = "rolled_back"
	return nil
}
