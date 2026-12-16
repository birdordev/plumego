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

type nativeReleaseWitness struct {
	Fingerprint string `json:"fingerprint"`
	Invocation  string `json:"invocation"`
}

func ExecuteProjectRelease(ctx context.Context, profile, id string, approved ProjectReleaseIntent, execute bool,
	authorize func(context.Context) error,
) (_ string, _ bool, retErr error) {
	if !identifier(id) || approved.Action != "deploy" && (approved.Action != "rollback" || approved.Limits != (ProjectResourceLimits{})) {
		return "", false, restorePhase("plan", errProjectRelease)
	}
	ctx, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	n, err := loadProjectReleaseWithLimits(ctx, profile, approved.Limits)
	if err != nil || n.Name != approved.Name || n.Version != approved.Version || n.artifact != approved.ArtifactSHA256 {
		return "", false, restorePhase("profile", errors.Join(errProjectRelease, err))
	}
	journal, lock, err := lockDeliveryDirectory(ctx, n.Journal, errProjectRelease)
	if err != nil {
		return "", false, restorePhase("journal", err)
	}
	defer func() {
		retErr = errors.Join(retErr, restorePhase("journal_close", errors.Join(lock.Close(), journal.Close())))
	}()
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return "", false, restorePhase("unit_directory", err)
	}
	defer func() { retErr = errors.Join(retErr, restorePhase("unit_directory_close", units.Close())) }()
	if retired, err := projectArchivePresent(units, n.Name); retired || err != nil {
		return "", false, restorePhase("baseline", errors.Join(ErrProjectReleaseIneligible, err))
	}
	recordFile := id + ".json"
	raw, err := readSiteDestination(journal, recordFile)
	if err == nil {
		state, err := n.observeRelease(ctx, units, journal, recordFile, raw, approved)
		return state, false, restorePhase("readback", err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", false, restorePhase("journal", err)
	}
	if !execute {
		return "", false, nil
	}
	if authorize == nil {
		return "", false, restorePhase("authorization", errProjectRelease)
	}
	before, err := n.baseline(ctx, units)
	if err != nil || n.intent(approved.Action, before) != approved {
		return "", false, restorePhase("baseline", errors.Join(errProjectRelease, err))
	}
	if err := n.verify(ctx); err != nil {
		return "", false, restorePhase("unit_validation", err)
	}
	if err := authorize(ctx); err != nil {
		return "", false, restorePhase("authorization", err)
	}
	current, err := n.baseline(ctx, units)
	if err != nil || current != before {
		return "", false, restorePhase("baseline", errors.Join(errProjectRelease, err))
	}
	raw, err = json.Marshal(nativeReleaseRecord{Fingerprint: approved.SHA256, Baseline: before, Witness: true})
	if err != nil {
		return "", false, restorePhase("journal", err)
	}
	if err := publishSiteContent(journal, recordFile, raw); err != nil {
		return "", false, restorePhase("journal", err)
	}
	if err := n.pinReleaseLimits(journal); err != nil {
		return "", false, restorePhase("project_limits", err)
	}
	if err := ctx.Err(); err != nil {
		return "", false, restorePhase("authorization", err)
	}
	applyErr := n.applyRelease(ctx, units, journal, recordFile, approved, before)
	if applyErr == nil {
		return "running", true, nil
	}
	// 回退的独立时限须容纳候选版本的停机配置。
	cleanupTimeout := (20 + time.Duration(n.stopTimeoutSeconds)) * time.Second
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if err := n.restore(cleanup, units, before); err != nil {
		return "", true, errors.Join(applyErr, restorePhase("rollback", err))
	}
	if err := publishSiteContent(journal, recordFile+".rollback", []byte(approved.SHA256)); err != nil {
		return "", true, errors.Join(applyErr, restorePhase("rollback_receipt", err))
	}
	return "rolled_back", true, applyErr
}

func (n nativeRelease) applyRelease(ctx context.Context, units, journal *os.Root, recordFile string,
	approved ProjectReleaseIntent, before nativeReleaseBaseline,
) error {
	if err := replaceProjectUnit(units, n.unit.Name, []byte(n.unit.Unit), before.Active == "absent"); err != nil {
		return restorePhase("unit_write", err)
	}
	if err := n.activate(ctx, n.unit.SHA256, "restart"); err != nil {
		return restorePhase("service_restart", err)
	}
	invocation, err := n.verifyReadiness(ctx, before.Invocation)
	if err != nil {
		return restorePhase("readiness", err)
	}
	body, err := json.Marshal(nativeReleaseWitness{Fingerprint: approved.SHA256, Invocation: invocation})
	if err != nil {
		return restorePhase("readiness_receipt", err)
	}
	return restorePhase("readiness_receipt", publishSiteContent(journal, recordFile+".ready", body))
}

func (n nativeRelease) observeRelease(ctx context.Context, units, journal *os.Root, recordFile string, raw []byte, approved ProjectReleaseIntent) (string, error) {
	var prior nativeReleaseRecord
	if err := decodeSiteJSON(raw, &prior); err != nil || prior.Fingerprint != approved.SHA256 || n.intent(approved.Action, prior.Baseline) != approved {
		return "", errors.Join(errProjectRelease, err)
	}
	marker, err := readSiteDestination(journal, recordFile+".rollback")
	if err == nil {
		if string(marker) == approved.SHA256 && n.reverted(ctx, units, prior.Baseline) {
			return "rolled_back", nil
		}
		return "", errProjectRelease
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var witness nativeReleaseWitness
	if prior.Witness || n.ReadinessURL != "" {
		marker, err := readSiteDestination(journal, recordFile+".ready")
		if err != nil {
			return "", err
		}
		if prior.Witness {
			if err := decodeSiteJSON(marker, &witness); err != nil || witness.Fingerprint != approved.SHA256 || witness.Invocation == "" {
				return "", errors.Join(errProjectRelease, err)
			}
		} else if string(marker) != approved.SHA256 {
			return "", errProjectRelease
		}
	}
	invocation, err := n.readyInvocation(ctx, n.unit.SHA256, prior.Baseline.Invocation)
	if err != nil || prior.Witness && invocation != witness.Invocation {
		return "", errors.Join(errProjectRelease, err)
	}
	return "running", nil
}

func (n nativeRelease) reverted(ctx context.Context, root *os.Root, before nativeReleaseBaseline) bool {
	current, err := n.baseline(ctx, root)
	if err != nil || current.Unit != before.Unit {
		return false
	}
	if before.Active == "failed" {
		return current.Active == "inactive"
	}
	return current.Active == before.Active
}

func readProjectUnit(root *os.Root, name string) (_ []byte, retErr error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > 64<<10 {
		return nil, errProjectRelease
	}
	file, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, errProjectRelease
	}
	raw, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	if err != nil || int64(len(raw)) != info.Size() {
		return nil, errProjectRelease
	}
	return raw, nil
}

func replaceProjectUnit(root *os.Root, unit string, raw []byte, first bool) error {
	if first {
		return publishSiteContent(root, unit, raw)
	}
	staged := ".plumego-project-unit-" + rand.Text()
	if err := publishSiteContent(root, staged, raw); err != nil {
		return err
	}
	if err := root.Rename(staged, unit); err != nil {
		return errors.Join(err, root.Remove(staged))
	}
	return syncWorkspaceFolder(root)
}

func (n nativeRelease) activate(ctx context.Context, sha, action string) error {
	service := n.service(sha)
	if err := service.command(ctx, "daemon-reload").Run(); err != nil {
		return err
	}
	return service.command(ctx, "--job-mode=fail", action, "--", n.unit.Name).Run()
}

func (n nativeRelease) readyInvocation(ctx context.Context, sha, previous string) (string, error) {
	service := n.service(sha)
	current, err := service.state(ctx)
	if err != nil || current.Active != "active" || current.Detail != "running" || current.Invocation == "" || current.Invocation == previous {
		return "", errors.Join(errProjectRelease, err)
	}
	delay := time.NewTimer(750 * time.Millisecond)
	defer delay.Stop()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-delay.C:
	}
	alive, err := service.state(ctx)
	if err != nil || alive != current {
		return "", errors.Join(errProjectRelease, err)
	}
	return current.Invocation, nil
}

func (n nativeRelease) restore(ctx context.Context, root *os.Root, before nativeReleaseBaseline) error {
	raw, err := readProjectUnit(root, n.unit.Name)
	if errors.Is(err, os.ErrNotExist) && before.Active == "absent" {
		return nil
	}
	if err != nil {
		return err
	}
	if sum(raw) == n.unit.SHA256 {
		if before.Active == "absent" {
			s := n.service(n.unit.SHA256)
			if err := s.command(ctx, "stop", "--", n.unit.Name).Run(); err != nil {
				return err
			}
			if err := root.Remove(n.unit.Name); err != nil {
				return err
			}
			return errors.Join(syncWorkspaceFolder(root), s.command(ctx, "daemon-reload").Run())
		}
		if err := replaceProjectUnit(root, n.unit.Name, []byte(before.Unit), false); err != nil {
			return err
		}
	} else if string(raw) != before.Unit {
		return errProjectRelease
	}
	sha := sum([]byte(before.Unit))
	if before.Active == "active" {
		if err := n.activate(ctx, sha, "restart"); err != nil {
			return err
		}
		_, err := n.readyInvocation(ctx, sha, before.Invocation)
		return err
	}
	if err := n.activate(ctx, sha, "stop"); err != nil {
		return err
	}
	state, err := n.service(sha).state(ctx)
	if err != nil || state.Active != "inactive" {
		return errors.Join(errProjectRelease, err)
	}
	return nil
}
