package delivery

import (
	"context"
	"errors"
	"time"
)

var ErrRecoveryProtectionExpired = errors.New("approved site recovery protection deadline has expired")

func (s SiteRecoveryDrillSummary) ProtectionValid() bool {
	return s.ProtectUntil.IsZero() || validRecoveryProtectionDeadline(s.ProtectUntil)
}

func (s SiteRecoveryDrillSummary) ProtectionCurrent(now time.Time) bool {
	return s.ProtectUntil.IsZero() || s.ProtectUntil.After(now)
}

func (d siteRecoveryDrill) protectSource(ctx context.Context) (retErr error) {
	p := d.profile
	if p.ProtectUntil.IsZero() {
		return nil
	}
	if !p.ProtectUntil.After(time.Now()) {
		return ErrRecoveryProtectionExpired
	}
	repo, err := openRecoveryRepository(ctx, p.Repository)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	if _, err := repo.lookupRecoveryPoint(p.PointID, p.PointSHA256); err != nil {
		return err
	}
	return repo.holdRecoveryPoint(ctx, p.PointID, p.PointSHA256, p.ProtectUntil)
}
