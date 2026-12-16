package delivery

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"time"
)

type lnmpNginxControl struct {
	invocations func(context.Context, []string) (string, error)
	signal      func(context.Context, string) error
}

func (c lnmpNginxControl) resumeBaseline(ctx context.Context, units *os.Root, candidate, previous nativeLNMPRelease) (_ nativeLNMPRuntimeBaseline, _ bool, retErr error) {
	var baseline nativeLNMPRuntimeBaseline
	root, err := openLNMPConfigRoot(candidate.site.Config)
	if err != nil {
		return baseline, false, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	started, err := checkLNMPReloadFiles(root, candidate, previous)
	if err != nil || !started {
		return baseline, started, err
	}
	if err := verifyLNMPUnitBaseline(units, candidate.units, previous.files); err != nil {
		return baseline, true, err
	}
	baseline.invocations, err = c.invocations(ctx, candidate.units)
	if err != nil {
		return baseline, true, err
	}
	if _, err := previous.awaitNginxRevisionOrStaged(ctx, candidate.site.nginxRevision()); err != nil {
		return baseline, true, errors.Join(errLNMPRelease, err)
	}
	current, err := c.invocations(ctx, candidate.units)
	if err != nil || current != baseline.invocations {
		return baseline, true, errors.Join(errLNMPRelease, err)
	}
	baseline.digest, err = nativeLNMPBootBaseline(baseline.invocations)
	return baseline, true, err
}

func checkLNMPReloadFiles(root *os.Root, candidate, previous nativeLNMPRelease) (bool, error) {
	files := candidate.nginxConfigFiles()
	started := false
	for name, expected := range previous.files {
		if slices.Contains(previous.units, name) {
			continue
		}
		body, exists, err := readLNMPInstalledFile(root, name)
		if err != nil || !exists {
			return false, errors.Join(errLNMPRelease, err)
		}
		if body == expected {
			continue
		}
		if !slices.Contains(files, name) || body != candidate.files[name] {
			return false, errLNMPRelease
		}
		started = true
	}
	return started, nil
}

func (c lnmpNginxControl) switchRelease(ctx context.Context, root *os.Root, candidate, previous nativeLNMPRelease, initial string) (string, error) {
	started, err := checkLNMPReloadFiles(root, candidate, previous)
	if err != nil {
		return "planned", err
	}
	loaded := false
	if started {
		// 回执可能在 HUP 生效后丢失。只补齐缺失的文件，不重复重载已生效的配置。
		loaded, err = previous.awaitNginxRevisionOrStaged(ctx, candidate.site.nginxRevision())
		if err != nil {
			return "planned", errors.Join(errLNMPRelease, err)
		}
	}
	err = c.applyRevision(ctx, root, candidate, previous, initial, loaded)
	if err == nil {
		return "active", nil
	}
	restore, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	if rollbackErr := c.applyRevision(restore, root, previous, candidate, initial, false); rollbackErr != nil {
		return "rollback_failed", errors.Join(err, rollbackErr)
	}
	return "rolled_back", err
}

func (c lnmpNginxControl) applyRevision(ctx context.Context, root *os.Root, r, old nativeLNMPRelease, initial string, loaded bool) error {
	// Accept each file only if it matches one of the two approved releases,
	// including after an interrupted write of the config and checksum pair.
	current, err := c.invocations(ctx, r.units)
	if err != nil || current != initial {
		return errors.Join(errLNMPRelease, err)
	}
	if err := replaceLNMPUnits(root, r.nginxConfigFiles(), r.files, old.files); err != nil {
		return err
	}
	if !loaded {
		if err := c.signal(ctx, r.units[2]); err != nil {
			return err
		}
	}
	if err := r.awaitNginxRevision(ctx); err != nil {
		return fmt.Errorf("native LNMP Nginx revision did not pass readiness: %w", err)
	}
	current, err = c.invocations(ctx, r.units)
	if err != nil || current != initial {
		return errors.Join(errLNMPRelease, err)
	}
	return nil
}

func (r nativeLNMPRelease) awaitNginxRevision(ctx context.Context) error {
	_, err := r.awaitNginxRevisionOrStaged(ctx, "")
	return err
}

func (r nativeLNMPRelease) awaitNginxRevisionOrStaged(ctx context.Context, staged string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	dialer := net.Dialer{Timeout: time.Second}
	client := http.Client{Transport: &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true}, Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	endpoint, want := nativeLNMPHealthURL(r.site.WebPort), r.site.nginxRevision()
	var lastErr error
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return false, err
		}
		res, err := client.Do(req)
		switch {
		case err != nil && ctx.Err() != nil:
			return false, errors.Join(ctx.Err(), lastErr, err)
		case err != nil:
			lastErr = err
		default:
			revisions := res.Header.Values(lnmpNginxRevisionHeader)
			lastErr = errors.Join(checkNginxRevision(res.StatusCode, revisions, want, staged), res.Body.Close())
			if lastErr == nil {
				return staged != "" && slices.Equal(revisions, []string{staged}), ctx.Err()
			}
		}
		select {
		case <-ctx.Done():
			return false, errors.Join(ctx.Err(), lastErr)
		case <-ticker.C:
		}
	}
	return false, errors.Join(ctx.Err(), lastErr)
}

func checkNginxRevision(status int, revisions []string, want, staged string) error {
	// 续办预检允许识别已加载但不健康的候选版，正式验收仍要求业务成功。
	if staged != "" && slices.Equal(revisions, []string{staged}) {
		return nil
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("nginx readiness returned HTTP %d", status)
	}
	if !slices.Equal(revisions, []string{want}) {
		return errors.New("nginx readiness received a different configuration revision")
	}
	return nil
}
