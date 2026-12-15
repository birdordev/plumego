package delivery

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

const maxScheduledRecoveryAgeMinutes = 30 * 24 * 60

var errSiteRecoverySchedule = errors.New("invalid scheduled site recovery source")
var errNoScheduledRecoveryPoint = errors.New("no active site recovery point meets the schedule cutoff and age")

type siteRecoveryProtectionSource struct {
	Repository     string `json:"repository"`
	Site           string `json:"site"`
	Mode           string `json:"mode"`
	SourceIdentity string `json:"source_identity"`
	MaxAgeMinutes  int    `json:"max_age_minutes"`
}

// ScheduledRecoveryPoint 标识计划时段内固定的联合恢复点。
type ScheduledRecoveryPoint struct {
	ID          string    `json:"id"`
	SHA256      string    `json:"sha256"`
	WindowStart time.Time `json:"window_start"`
	WindowEnd   time.Time `json:"window_end"`
}

func (s siteRecoveryProtectionSource) valid() bool {
	return safeAbsolute(s.Repository) && namePattern.MatchString(s.Site) &&
		s.MaxAgeMinutes > 0 && s.MaxAgeMinutes <= maxScheduledRecoveryAgeMinutes &&
		(s.Mode == "compose" && identifier(s.SourceIdentity) ||
			s.Mode == NativeRecoveryDrillMode && hexDigestPattern.MatchString(s.SourceIdentity))
}

func (s siteRecoveryProtectionSource) eligible(point SiteRecoveryPoint, slot time.Time) bool {
	if point.bundleSource() != s.Site || point.WindowEnd.After(slot) ||
		point.WindowStart.Before(slot.Add(-time.Duration(s.MaxAgeMinutes)*time.Minute)) {
		return false
	}
	if s.Mode == NativeRecoveryDrillMode {
		return point.NativeLNMP != nil && point.NativeLNMP.HostSHA256 == s.SourceIdentity
	}
	return point.NativeLNMP == nil && point.Database.Manifest.EngineID == s.SourceIdentity
}

func (s siteRecoveryProtectionSource) readScheduledPoint(payload io.Reader, meta SnapshotManifest, slot time.Time) (ScheduledRecoveryPoint, error) {
	selected, err := readRecoveryBundlePoint(tar.NewReader(payload))
	if err != nil || !s.eligible(selected.Point, slot) || selected.Point.Database.Manifest.Engine != meta.EngineID ||
		selected.Point.Database.Manifest.Database != meta.Database {
		return ScheduledRecoveryPoint{}, errors.Join(errSiteRecoverySchedule, err)
	}
	return ScheduledRecoveryPoint{ID: selected.Point.ID, SHA256: selected.SHA256,
		WindowStart: selected.Point.WindowStart, WindowEnd: selected.Point.WindowEnd}, nil
}

func (s siteRecoveryProtectionSource) backup(ctx context.Context, backupID string, slot time.Time) (_ SnapshotManifest, retErr error) {
	repo, err := openRecoveryRepository(ctx, s.Repository)
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	if _, err := repo.root.Lstat(backupID); err == nil {
		return SnapshotManifest{}, errSnapshotExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return SnapshotManifest{}, err
	}
	receipt, err := s.latestRecoveryPoint(ctx, repo, slot)
	if err != nil {
		return SnapshotManifest{}, err
	}
	return repo.exportSiteRecoveryBundle(ctx, receipt, backupID)
}

func (s siteRecoveryProtectionSource) latestRecoveryPoint(ctx context.Context, repo *snapshotRepository, slot time.Time) (_ SiteRecoveryReceipt, retErr error) {
	root, err := repo.recoveryPointRoot(false)
	if errors.Is(err, os.ErrNotExist) {
		return SiteRecoveryReceipt{}, errNoScheduledRecoveryPoint
	}
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	dir, err := root.Open(".")
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	var best SiteRecoveryReceipt
	for {
		entries, readErr := dir.ReadDir(128)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return SiteRecoveryReceipt{}, readErr
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return SiteRecoveryReceipt{}, err
			}
			if strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			id, suffix := strings.CutSuffix(entry.Name(), ".json")
			if !suffix || !namePattern.MatchString(id) {
				return SiteRecoveryReceipt{}, errSiteRecoveryPoint
			}
			receipt, err := readRecoveryPoint(root, entry.Name(), id)
			if err != nil {
				return SiteRecoveryReceipt{}, err
			}
			if s.eligible(receipt.Point, slot) && recoveryPointLater(receipt.Point, best.Point) {
				best = receipt
			}
		}
		if readErr != nil {
			break
		}
	}
	if best.SHA256 == "" {
		return SiteRecoveryReceipt{}, errNoScheduledRecoveryPoint
	}
	return best, nil
}

func recoveryPointLater(candidate, current SiteRecoveryPoint) bool {
	if order := candidate.WindowEnd.Compare(current.WindowEnd); order != 0 {
		return order > 0
	}
	if order := candidate.WindowStart.Compare(current.WindowStart); order != 0 {
		return order > 0
	}
	return candidate.ID < current.ID
}
