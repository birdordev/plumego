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

func (c lnmpNginxControl) switchRelease(ctx context.Context, root *os.Root, candidate, previous nativeLNMPRelease, initial string) (string, error) {
	err := c.applyRevision(ctx, root, candidate, previous, initial)
	if err == nil {
		return "active", nil
	}
	restore, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	if rollbackErr := c.applyRevision(restore, root, previous, candidate, initial); rollbackErr != nil {
		return "rollback_failed", errors.Join(err, rollbackErr)
	}
	return "rolled_back", err
}

func (c lnmpNginxControl) applyRevision(ctx context.Context, root *os.Root, r, old nativeLNMPRelease, initial string) error {
	// Accept each file only if it matches one of the two approved releases,
	// including after an interrupted write of the config and checksum pair.
	current, err := c.invocations(ctx, r.units)
	if err != nil || current != initial {
		return errors.Join(errLNMPRelease, err)
	}
	if err := replaceLNMPUnits(root, r.nginxConfigFiles(), r.files, old.files); err != nil {
		return err
	}
	if err := c.signal(ctx, r.units[2]); err != nil {
		return err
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
			return err
		}
		res, err := client.Do(req)
		switch {
		case err != nil && ctx.Err() != nil:
			return errors.Join(ctx.Err(), lastErr, err)
		case err != nil:
			lastErr = err
		case res.StatusCode < 200 || res.StatusCode >= 300:
			lastErr = errors.Join(fmt.Errorf("Nginx readiness returned HTTP %d", res.StatusCode), res.Body.Close())
		case !slices.Equal(res.Header.Values(lnmpNginxRevisionHeader), []string{want}):
			lastErr = errors.Join(errors.New("Nginx readiness received a different configuration revision"), res.Body.Close())
		default:
			lastErr = res.Body.Close()
			if lastErr == nil {
				return ctx.Err()
			}
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), lastErr)
		case <-ticker.C:
		}
	}
	return errors.Join(ctx.Err(), lastErr)
}
