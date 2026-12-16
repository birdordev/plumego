package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type SnapshotRetentionEntry struct {
	ID             string `json:"id"`
	ManifestSHA256 string `json:"manifest_sha256"`
	Bytes          int64  `json:"bytes"`
}

type SnapshotRetentionPlan struct {
	Repository string                   `json:"repository"`
	Policy     SnapshotRepositoryPolicy `json:"policy"`
	Cutoff     time.Time                `json:"cutoff"`
	Remove     []SnapshotRetentionEntry `json:"remove"`
	Protected  []SnapshotRetentionEntry `json:"protected"`
	Unverified []string                 `json:"unverified"`
	Retired    []string                 `json:"pending_reclaim"`
	Blocked    []SnapshotReclaimIssue   `json:"blocked_reclaim,omitempty"`
	SHA256     string                   `json:"sha256,omitempty"`
}

type SnapshotRetentionResult struct {
	PlanSHA256 string                 `json:"plan_sha256"`
	Retired    []string               `json:"retired"`
	Reclaimed  []string               `json:"reclaimed"`
	Blocked    []SnapshotReclaimIssue `json:"blocked_reclaim,omitempty"`
}

type snapshotRetentionCandidate struct {
	manifest SnapshotManifest
	entry    SnapshotRetentionEntry
	legacy   bool
}

type restorePointScope struct {
	engine, engineID, source, database, image, admissionArchiveDatabase string
}

func (m SnapshotManifest) retentionScope() restorePointScope {
	return restorePointScope{m.Engine, m.EngineID, m.Source, m.Database, m.Image, m.AdmissionArchiveDatabase}
}

func PlanSnapshotRetention(ctx context.Context, path string, now time.Time) (_ SnapshotRetentionPlan, retErr error) {
	repo, err := openSnapshotRepository(ctx, path)
	if err != nil {
		return SnapshotRetentionPlan{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	return repo.retentionPlan(ctx, now)
}

func (r *snapshotRepository) retentionPlan(ctx context.Context, now time.Time) (SnapshotRetentionPlan, error) {
	if r.policy == nil || r.policy.RetainDays == 0 {
		return SnapshotRetentionPlan{}, errors.New("snapshot retention requires a configured retention policy")
	}
	inventory, err := r.inventory(ctx, "")
	if err != nil {
		return SnapshotRetentionPlan{}, err
	}
	recoveryArtifacts, err := r.protectedRecoveryArtifacts(ctx)
	if err != nil {
		return SnapshotRetentionPlan{}, err
	}
	plan := SnapshotRetentionPlan{Repository: r.path, Policy: *r.policy,
		Cutoff: now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -r.policy.RetainDays),
		Remove: []SnapshotRetentionEntry{}, Protected: []SnapshotRetentionEntry{},
		Unverified: []string{}, Retired: []string{}}
	pins := make(map[string]string, len(r.policy.Protected))
	pinnedIDs := make(map[string]bool, len(r.policy.Protected))
	pinnedDigests := make(map[string]bool, len(r.policy.Protected))
	for _, pin := range r.policy.Protected {
		pins[pin.ID] = pin.ManifestSHA256
		pinnedIDs[pin.ID] = true
		pinnedDigests[pin.ManifestSHA256] = true
	}
	retired := make(map[string]bool, len(inventory.retired))
	for _, name := range inventory.retired {
		retired[name] = true
	}
	items := make([]snapshotRetentionCandidate, 0, len(inventory.published))
	for _, id := range inventory.published {
		if err := ctx.Err(); err != nil {
			return SnapshotRetentionPlan{}, err
		}
		item, ok := r.retentionCandidate(id)
		digest := pins[id]
		if !ok || digest != "" && digest != item.entry.ManifestSHA256 {
			plan.Unverified = append(plan.Unverified, id)
			delete(pins, id)
			continue
		}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b snapshotRetentionCandidate) int {
		if order := b.manifest.CreatedAt.Compare(a.manifest.CreatedAt); order != 0 {
			return order
		}
		return strings.Compare(a.entry.ID, b.entry.ID)
	})
	kept := make(map[restorePointScope]int)
	calendar := newSnapshotRetentionCalendar(now, r.policy.RetainWeekly, r.policy.RetainMonthly)
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return SnapshotRetentionPlan{}, err
		}
		pinned := pins[item.entry.ID] != ""
		delete(pins, item.entry.ID)
		if !r.verifyRetentionCandidate(ctx, item) {
			plan.Unverified = append(plan.Unverified, item.entry.ID)
			continue
		}
		m := item.manifest
		scope := m.retentionScope()
		calendarPoint := calendar.keep(m)
		if !m.CreatedAt.Before(plan.Cutoff) || kept[scope] < r.policy.RetainLast || recoveryArtifacts[m.ID] || pinned || calendarPoint {
			plan.Protected = append(plan.Protected, item.entry)
			// 未来时间的制品继续保留，但不可取代已知的恢复点。
			if !m.CreatedAt.After(now) {
				kept[scope]++
			}
			continue
		}
		if retired[snapshotRetiredPrefix+item.entry.ManifestSHA256] {
			plan.Blocked = append(plan.Blocked, SnapshotReclaimIssue{item.entry.ID, "retirement_collision"})
			continue
		}
		if files, err := r.reclaimLayout(item.entry.ID, item.legacy); err != nil || files.payload == "" {
			plan.Blocked = append(plan.Blocked, SnapshotReclaimIssue{item.entry.ID, "unexpected_layout"})
			continue
		}
		plan.Remove = append(plan.Remove, item.entry)
	}
	for id := range pins {
		plan.Unverified = append(plan.Unverified, id)
	}
	slices.Sort(plan.Unverified)
	for _, name := range inventory.retired {
		if err := ctx.Err(); err != nil {
			return SnapshotRetentionPlan{}, err
		}
		item, problem := r.inspectRetired(ctx, name)
		if problem == "" && (pinnedIDs[item.entry.ID] || recoveryArtifacts[item.entry.ID] || pinnedDigests[item.entry.ManifestSHA256]) {
			problem = "protected"
		}
		if problem != "" {
			plan.Blocked = append(plan.Blocked, SnapshotReclaimIssue{name, problem})
			continue
		}
		plan.Retired = append(plan.Retired, name)
	}
	if err := ctx.Err(); err != nil {
		return SnapshotRetentionPlan{}, err
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return SnapshotRetentionPlan{}, err
	}
	plan.SHA256 = sum(raw)
	return plan, nil
}

func (r *snapshotRepository) retentionCandidate(id string) (snapshotRetentionCandidate, bool) {
	item, ok := r.readRetentionCandidate(id)
	return item, ok && item.entry.ID == id
}

func (r *snapshotRepository) readRetentionCandidate(id string) (snapshotRetentionCandidate, bool) {
	var result snapshotRetentionCandidate
	path := filepath.Join(r.path, id, "manifest.json")
	if privateDirectory(filepath.Join(r.path, id)) != nil {
		return result, false
	}
	if _, err := r.root.Lstat(filepath.Join(id, "manifest.json")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return r.legacyRetentionCandidate(id)
		}
		return result, false
	}
	body, err := readPrivate(path, 64<<10)
	if err != nil || decodeSiteJSON(body, &result.manifest) != nil ||
		!selfContainedSnapshot(result.manifest) || !namePattern.MatchString(result.manifest.ID) ||
		!hexDigestPattern.MatchString(result.manifest.SHA256) || result.manifest.Bytes <= 0 ||
		result.manifest.Bytes > maxSnapshotBytes || result.manifest.CreatedAt.IsZero() {
		return result, false
	}
	result.entry = SnapshotRetentionEntry{ID: result.manifest.ID, Bytes: result.manifest.Bytes, ManifestSHA256: sum(body)}
	return result, true
}

func (r *snapshotRepository) legacyRetentionCandidate(id string) (snapshotRetentionCandidate, bool) {
	var result snapshotRetentionCandidate
	var legacy DatabaseSnapshot
	body, err := readPrivate(filepath.Join(r.path, id, "bundle.json"), 64<<10)
	if err != nil || decodeSiteJSON(body, &legacy) != nil || !namePattern.MatchString(legacy.ID) || !namePattern.MatchString(legacy.Source) ||
		!identifier(legacy.Engine) || !imagePattern.MatchString(legacy.Image) || !sqlNamePattern.MatchString(legacy.Database) ||
		legacy.Bytes <= 0 || legacy.Bytes > maxDatabaseBackup || !hexDigestPattern.MatchString(legacy.SQLSHA256) || legacy.CreatedAt.IsZero() {
		return result, false
	}
	result.manifest = SnapshotManifest{ID: legacy.ID, Engine: "postgresql", EngineID: legacy.Engine, Source: legacy.Source,
		Database: legacy.Database, Image: legacy.Image, CreatedAt: legacy.CreatedAt, Bytes: int64(legacy.Bytes), SHA256: legacy.SQLSHA256}
	result.entry = SnapshotRetentionEntry{ID: legacy.ID, Bytes: int64(legacy.Bytes), ManifestSHA256: sum(body)}
	result.legacy = true
	return result, true
}

func selfContainedSnapshot(meta SnapshotManifest) bool {
	if meta.Version != 1 || !namePattern.MatchString(meta.Source) {
		return false
	}
	switch meta.Engine {
	case projectDataSnapshotEngine:
		return hexDigestPattern.MatchString(meta.EngineID) && hexDigestPattern.MatchString(meta.ProjectDataIntentSHA256) &&
			(meta.ProjectDataTreeSHA256 == "" || hexDigestPattern.MatchString(meta.ProjectDataTreeSHA256))
	case "website-files", "mysql", "postgresql", "redis", "valkey", "clickhouse", clickHouseChainEngine, pvcFilesEngine,
		nativeLNMPConfigEngine, nativeLNMPMySQLEngine, panelSnapshotEngine, siteRecoveryBundleEngine:
		return true
	default:
		return false
	}
}

func (r *snapshotRepository) verifyRetentionCandidate(ctx context.Context, item snapshotRetentionCandidate) bool {
	if item.legacy {
		if err := ctx.Err(); err != nil {
			return false
		}
		current, ok := r.legacyRetentionCandidate(item.entry.ID)
		if !ok || current != item {
			return false
		}
		body, err := readPrivate(filepath.Join(r.path, item.entry.ID, "database.sql"), item.entry.Bytes)
		return err == nil && int64(len(body)) == item.entry.Bytes && sum(body) == item.manifest.SHA256
	}
	meta, f, err := openSnapshot(r.path, item.entry.ID)
	if err != nil {
		return false
	}
	var verifyErr error
	if meta == item.manifest {
		verifyErr = verifySnapshot(ctx, f, meta)
	}
	closeErr := f.Close()
	return meta == item.manifest && errors.Join(verifyErr, closeErr) == nil
}

func ApplySnapshotRetention(ctx context.Context, path, fingerprint string, now time.Time) (result SnapshotRetentionResult, retErr error) {
	result = SnapshotRetentionResult{Retired: []string{}, Reclaimed: []string{}}
	if !hexDigestPattern.MatchString(fingerprint) {
		return result, errors.New("retention requires a preview digest")
	}
	repo, err := openSnapshotRepository(ctx, path)
	if err != nil {
		return result, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	plan, err := repo.retentionPlan(ctx, now)
	if err != nil {
		return result, err
	}
	if plan.SHA256 != fingerprint {
		return result, errors.New("snapshot retention preview is stale")
	}
	result.PlanSHA256 = plan.SHA256
	result.Blocked = plan.Blocked
	for _, name := range plan.Retired {
		if err := repo.reclaimSnapshot(ctx, name); err != nil {
			return result, err
		}
		result.Reclaimed = append(result.Reclaimed, name)
	}
	for _, entry := range plan.Remove {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		name := snapshotRetiredPrefix + entry.ManifestSHA256
		if _, err := repo.root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return result, errors.Join(errors.New("snapshot retirement destination unavailable"), err)
		}
		if err := repo.root.Rename(entry.ID, name); err != nil {
			return result, err
		}
		result.Retired = append(result.Retired, entry.ID)
		if err := syncDeliveryDirectory(repo.path); err != nil {
			return result, err
		}
		if err := repo.reclaimSnapshot(ctx, name); err != nil {
			return result, err
		}
		result.Reclaimed = append(result.Reclaimed, name)
	}
	return result, nil
}
