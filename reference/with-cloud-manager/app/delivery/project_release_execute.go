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

func ExecuteProjectRelease(ctx context.Context, profile, id string, approved ProjectReleaseIntent, execute bool,
	authorize func(context.Context) error,
) (string, bool) {
	if !identifier(id) || (approved.Action != "deploy" && approved.Action != "rollback") {
		return "", false
	}
	ctx, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	n, err := loadProjectRelease(ctx, profile)
	if err != nil || n.Name != approved.Name || n.Version != approved.Version || n.artifact != approved.ArtifactSHA256 {
		return "", false
	}
	journal, lock, err := lockDeliveryDirectory(ctx, n.Journal, errProjectRelease)
	if err != nil {
		return "", false
	}
	defer func() { _ = errors.Join(lock.Close(), journal.Close()) }()
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return "", false
	}
	defer func() { _ = units.Close() }()
	recordFile := id + ".json"
	if raw, err := readSiteDestination(journal, recordFile); err == nil {
		var prior nativeReleaseRecord
		if decodeSiteJSON(raw, &prior) != nil || prior.Fingerprint != approved.SHA256 ||
			n.intent(approved.Action, prior.Baseline) != approved {
			return "", false
		}
		if marker, err := readSiteDestination(journal, recordFile+".rollback"); err == nil &&
			string(marker) == approved.SHA256 {
			if n.reverted(ctx, units, prior.Baseline) {
				return "rolled_back", false
			}
			return "", false
		}
		if n.ReadinessURL != "" {
			marker, err := readSiteDestination(journal, recordFile+".ready")
			if err != nil || string(marker) != approved.SHA256 {
				return "", false
			}
		}
		if n.ready(ctx, n.unit.SHA256, prior.Baseline.Invocation) {
			return "running", false
		}
		return "", false
	}
	if _, err := journal.Lstat(recordFile); !errors.Is(err, os.ErrNotExist) || !execute || authorize == nil {
		return "", false
	}
	before, err := n.baseline(ctx, units)
	if err != nil || n.intent(approved.Action, before) != approved || n.verify(ctx) != nil || authorize(ctx) != nil {
		return "", false
	}
	current, err := n.baseline(ctx, units)
	if err != nil || current != before {
		return "", false
	}
	raw, err := json.Marshal(nativeReleaseRecord{Fingerprint: approved.SHA256, Baseline: before})
	if err != nil || publishSiteContent(journal, recordFile, raw) != nil {
		return "", false
	}
	if err := replaceProjectUnit(units, n.unit.Name, []byte(n.unit.Unit), before.Active == "absent"); err == nil &&
		n.activate(ctx, n.unit.SHA256, "restart") && n.verifyReadiness(ctx, before.Invocation) &&
		(n.ReadinessURL == "" || publishSiteContent(journal, recordFile+".ready", []byte(approved.SHA256)) == nil) {
		return "running", true
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if n.restore(cleanup, units, before) && publishSiteContent(journal, recordFile+".rollback", []byte(approved.SHA256)) == nil {
		return "rolled_back", true
	}
	return "", true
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

func readProjectUnit(root *os.Root, name string) ([]byte, error) {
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
	defer func() { _ = file.Close() }()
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
	defer func() { _ = root.Remove(staged) }()
	if err := root.Rename(staged, unit); err != nil {
		return err
	}
	return syncWorkspaceFolder(root)
}

func (n nativeRelease) activate(ctx context.Context, sha, action string) bool {
	service := n.service(sha)
	return service.command(ctx, "daemon-reload").Run() == nil &&
		service.command(ctx, "--job-mode=fail", action, "--", n.unit.Name).Run() == nil
}

func (n nativeRelease) ready(ctx context.Context, sha, previous string) bool {
	service := n.service(sha)
	current, err := service.state(ctx)
	if err != nil || current.Active != "active" || current.Detail != "running" || current.Invocation == "" || current.Invocation == previous {
		return false
	}
	delay := time.NewTimer(750 * time.Millisecond)
	defer delay.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-delay.C:
	}
	alive, err := service.state(ctx)
	return err == nil && alive == current
}

func (n nativeRelease) restore(ctx context.Context, root *os.Root, before nativeReleaseBaseline) bool {
	raw, err := readProjectUnit(root, n.unit.Name)
	if errors.Is(err, os.ErrNotExist) && before.Active == "absent" {
		return true
	}
	if err != nil {
		return false
	}
	if sum(raw) == n.unit.SHA256 {
		if before.Active == "absent" {
			s := n.service(n.unit.SHA256)
			return s.command(ctx, "stop", "--", n.unit.Name).Run() == nil &&
				root.Remove(n.unit.Name) == nil && syncWorkspaceFolder(root) == nil && s.command(ctx, "daemon-reload").Run() == nil
		}
		if err := replaceProjectUnit(root, n.unit.Name, []byte(before.Unit), false); err != nil {
			return false
		}
	} else if string(raw) != before.Unit {
		return false
	}
	sha := sum([]byte(before.Unit))
	if before.Active == "active" {
		return n.activate(ctx, sha, "restart") && n.ready(ctx, sha, before.Invocation)
	}
	if !n.activate(ctx, sha, "stop") {
		return false
	}
	state, err := n.service(sha).state(ctx)
	return err == nil && state.Active == "inactive"
}
