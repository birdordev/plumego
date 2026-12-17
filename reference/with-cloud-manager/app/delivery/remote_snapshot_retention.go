package delivery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

type RemoteRetirementRef struct {
	ID             string `json:"id"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

type RemoteRetentionPolicy struct {
	RetainDays    int                   `json:"retain_days"`
	RetainLast    int                   `json:"retain_last"`
	Protected     []RemoteRetirementRef `json:"protected,omitempty"`
	RetainWeekly  int                   `json:"retain_weekly,omitempty"`
	RetainMonthly int                   `json:"retain_monthly,omitempty"`
}

type RemoteRetentionPlan struct {
	Backend             string                   `json:"backend"`
	Remote              string                   `json:"remote"`
	Prefix              string                   `json:"prefix"`
	Policy              RemoteRetentionPolicy    `json:"policy"`
	Cutoff              time.Time                `json:"cutoff"`
	Remove              []SnapshotRetentionEntry `json:"remove"`
	Protected           []SnapshotRetentionEntry `json:"protected"`
	Unverified          []RemoteRetirementRef    `json:"unverified"`
	RepositoryProtected []RemoteRetirementRef    `json:"repository_protected,omitempty"`
	UnresolvedProtected []RemoteRetirementRef    `json:"unresolved_protected,omitempty"`
	Pending             []SnapshotRetentionEntry `json:"pending_reclaim"`
	SHA256              string                   `json:"sha256,omitempty"`
}

type RemoteDeleteReconciliation struct {
	RemoteRetirementRef
	Object string `json:"object"`
}

type RemoteRetentionResult struct {
	Reconciled []RemoteDeleteReconciliation `json:"reconciled_deletes,omitempty"`
	PlanSHA256 string                       `json:"plan_sha256"`
	Reclaimed  []RemoteRetirementRef        `json:"reclaimed"`
}

var errRemoteRetirementPending = errors.New("remote snapshot retirement needs reconciliation")
var errRemoteProtectionUnverified = errors.New("remote snapshot retention blocked: verify unresolved_protected in the preview")
var errRemoteRetentionStale = errors.New("remote snapshot retention preview is stale")

const remoteRetirementFile = "retirement.json"

type remoteRetentionSession struct {
	profileFile string
	policyFile  string
	transfer    SnapshotTransfer
	repo        *snapshotRepository
	policy      RemoteRetentionPolicy
	pins        map[remoteSnapshotKey]bool
}

func openRemoteRetention(ctx context.Context, profile, policyFile string) (remoteRetentionSession, error) {
	session := remoteRetentionSession{profileFile: profile, policyFile: policyFile}
	if err := DecodeFile(policyFile, &session.policy); err != nil {
		return session, err
	}
	policy := &session.policy
	if policy.RetainDays < 1 || policy.RetainDays > 3650 || policy.RetainLast < 1 ||
		policy.RetainLast > maxRemoteSnapshotCandidates || len(policy.Protected) > maxRemoteSnapshotCandidates ||
		!validRetentionCalendar(policy.RetainWeekly, policy.RetainMonthly) {
		return session, errors.New("invalid remote snapshot retention policy")
	}
	session.pins = make(map[remoteSnapshotKey]bool)
	for _, pin := range policy.Protected {
		key := remoteSnapshotKey{id: pin.ID, checksum: pin.ManifestSHA256}
		if !namePattern.MatchString(pin.ID) || !hexDigestPattern.MatchString(pin.ManifestSHA256) || session.pins[key] {
			return session, errors.New("invalid remote snapshot retention pin")
		}
		session.pins[key] = true
	}
	slices.SortFunc(policy.Protected, compareRetirementRef)
	t, err := loadSnapshotTransfer(ctx, profile, true, false)
	if err != nil {
		return session, err
	}
	if !t.RemoteRetention || t.BackupID != "" {
		return session, errors.New("remote retention requires an enabled, whole-prefix transfer profile")
	}
	session.transfer = t
	if err := session.checkConfig(); err != nil {
		return session, err
	}
	session.repo, err = openSnapshotRepository(ctx, t.Repository)
	if err == nil && session.repo.lock == nil {
		err = errors.Join(errSnapshotRepositoryLock, session.repo.closeChecked())
	}
	return session, err
}

func PlanRemoteSnapshotRetention(ctx context.Context, profile, policy string, now time.Time) (_ RemoteRetentionPlan, retErr error) {
	session, err := openRemoteRetention(ctx, profile, policy)
	if err != nil {
		return RemoteRetentionPlan{}, err
	}
	defer func() { retErr = errors.Join(retErr, session.repo.closeChecked()) }()
	return session.plan(ctx, now)
}

func compareRetirementRef(a, b RemoteRetirementRef) int {
	return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.ManifestSHA256, b.ManifestSHA256))
}

func (s remoteRetentionSession) plan(ctx context.Context, now time.Time) (RemoteRetentionPlan, error) {
	t := s.transfer
	objects, err := t.listRemoteObjects(ctx, true)
	if err != nil {
		return RemoteRetentionPlan{}, err
	}
	active, err := s.repo.protectedRecoveryArtifacts(ctx)
	if err != nil {
		return RemoteRetentionPlan{}, err
	}
	plan := RemoteRetentionPlan{Backend: t.Backend, Remote: t.Remote, Prefix: t.Prefix, Policy: s.policy,
		Cutoff: now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -s.policy.RetainDays),
		Remove: []SnapshotRetentionEntry{}, Protected: []SnapshotRetentionEntry{},
		Unverified: []RemoteRetirementRef{}, Pending: []SnapshotRetentionEntry{}}
	plan.RepositoryProtected = repositoryProtection(s.repo.policy, active, objects)
	localPins := make(map[string]bool, len(plan.RepositoryProtected))
	for _, pin := range plan.RepositoryProtected {
		localPins[pin.ID] = true
	}
	var candidates []snapshotRetentionCandidate
	for key, files := range objects {
		t.BackupID = key.id
		item, err := t.remoteRetentionCandidate(ctx, key, files)
		if ctx.Err() != nil {
			return RemoteRetentionPlan{}, ctx.Err()
		}
		pinned := s.pins[key] || localPins[key.id]
		switch {
		case err != nil || pinned && files.retirement:
			// 退役中的保护项可能只剩标记，不能作为可还原的副本。
			plan.Unverified = append(plan.Unverified, RemoteRetirementRef{key.id, key.checksum})
		case files.manifest:
			candidates = append(candidates, item)
		default:
			plan.Pending = append(plan.Pending, item.entry)
		}
	}
	slices.SortFunc(candidates, func(a, b snapshotRetentionCandidate) int {
		return cmp.Or(b.manifest.CreatedAt.Compare(a.manifest.CreatedAt), compareRemoteRetentionEntry(a.entry, b.entry))
	})
	kept := make(map[restorePointScope]int)
	calendar := newSnapshotRetentionCalendar(now, s.policy.RetainWeekly, s.policy.RetainMonthly)
	for _, item := range candidates {
		meta := item.manifest
		scope := meta.retentionScope()
		key := remoteSnapshotKey{id: item.entry.ID, checksum: item.entry.ManifestSHA256}
		calendarPoint := calendar.keep(meta)
		if !meta.CreatedAt.Before(plan.Cutoff) || kept[scope] < s.policy.RetainLast || s.pins[key] || localPins[key.id] || calendarPoint {
			plan.Protected = append(plan.Protected, item.entry)
			if !meta.CreatedAt.After(now) {
				kept[scope]++
			}
			continue
		}
		plan.Remove = append(plan.Remove, item.entry)
	}
	plan.checkProtection()
	slices.SortFunc(plan.Protected, compareRemoteRetentionEntry)
	slices.SortFunc(plan.Pending, compareRemoteRetentionEntry)
	slices.SortFunc(plan.Unverified, compareRetirementRef)
	if err := s.checkConfig(); err != nil {
		return RemoteRetentionPlan{}, err
	}
	body, err := json.Marshal(plan)
	if err != nil {
		return RemoteRetentionPlan{}, err
	}
	binding, err := json.Marshal(struct {
		Profile      SnapshotTransfer
		ConfigSHA256 string
	}{s.transfer, s.transfer.configSHA})
	if err != nil {
		return RemoteRetentionPlan{}, err
	}
	plan.SHA256 = sum(append(body, binding...))
	return plan, nil
}

// 同一仓库可以协调多个前缀，仅将当前前缀出现过的编号纳入审批。
func repositoryProtection(policy *SnapshotRepositoryPolicy, active []SnapshotRetentionPin, objects map[remoteSnapshotKey]remoteSnapshotObjects) []RemoteRetirementRef {
	if policy != nil {
		active = append(active, policy.Protected...)
	}
	if len(active) == 0 {
		return nil
	}
	ids := make(map[string]bool, len(objects))
	for key := range objects {
		ids[key.id] = true
	}
	var pins []RemoteRetirementRef
	for _, pin := range sortedProtectionPins(active) {
		if ids[pin.ID] {
			pins = append(pins, RemoteRetirementRef(pin))
		}
	}
	return pins
}

// 仅完整读回的发布制品可以满足显式保护要求。同编号的其他清单不能替代指定摘要。
func (p *RemoteRetentionPlan) checkProtection() {
	p.UnresolvedProtected = nil
	if len(p.Policy.Protected) == 0 && len(p.RepositoryProtected) == 0 {
		return
	}
	verified := make(map[RemoteRetirementRef]bool, len(p.Protected))
	for _, item := range p.Protected {
		verified[RemoteRetirementRef{ID: item.ID, ManifestSHA256: item.ManifestSHA256}] = true
	}
	for _, pins := range [][]RemoteRetirementRef{p.Policy.Protected, p.RepositoryProtected} {
		for _, pin := range pins {
			if !verified[pin] {
				p.UnresolvedProtected = append(p.UnresolvedProtected, pin)
			}
		}
	}
	slices.SortFunc(p.UnresolvedProtected, compareRetirementRef)
	p.UnresolvedProtected = slices.Compact(p.UnresolvedProtected)
}

func compareRemoteRetentionEntry(a, b SnapshotRetentionEntry) int {
	return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.ManifestSHA256, b.ManifestSHA256))
}

func (t SnapshotTransfer) remoteRetentionCandidate(ctx context.Context, key remoteSnapshotKey, files remoteSnapshotObjects) (snapshotRetentionCandidate, error) {
	var candidate snapshotRetentionCandidate
	if !files.retirement && (!files.manifest || !files.payload) {
		return candidate, errSnapshotTransfer
	}
	if files.manifest && !files.payload {
		return candidate, errSnapshotTransfer
	}
	var manifest SnapshotManifest
	if files.retirement {
		_, meta, err := t.fetchRemoteManifest(ctx, key.checksum, remoteRetirementFile)
		if err != nil {
			return candidate, err
		}
		manifest = meta
	}
	if files.manifest {
		_, meta, err := t.fetchManifest(ctx, key.checksum)
		if err != nil {
			return candidate, err
		}
		manifest = meta
	}
	if !selfContainedSnapshot(manifest) {
		return candidate, errSnapshotTransfer
	}
	if files.payload {
		if err := t.verifyRemote(ctx, t.remotePath(key.checksum, "payload"), manifest); err != nil {
			return candidate, err
		}
	}
	candidate.manifest = manifest
	candidate.entry = SnapshotRetentionEntry{ID: key.id, ManifestSHA256: key.checksum, Bytes: manifest.Bytes}
	return candidate, nil
}

func (s remoteRetentionSession) checkConfig() error {
	var current SnapshotTransfer
	if err := DecodeFile(s.profileFile, &current); err != nil {
		return err
	}
	current.configSHA = s.transfer.configSHA
	if current != s.transfer {
		return errRemoteRetentionStale
	}
	var policy RemoteRetentionPolicy
	if err := DecodeFile(s.policyFile, &policy); err != nil {
		return err
	}
	slices.SortFunc(policy.Protected, compareRetirementRef)
	if policy.RetainDays != s.policy.RetainDays || policy.RetainLast != s.policy.RetainLast ||
		policy.RetainWeekly != s.policy.RetainWeekly || policy.RetainMonthly != s.policy.RetainMonthly ||
		!slices.Equal(policy.Protected, s.policy.Protected) {
		return errRemoteRetentionStale
	}
	if s.repo != nil {
		currentRepo := snapshotRepository{path: s.repo.path, root: s.repo.root}
		if err := currentRepo.loadPolicy(); err != nil {
			return err
		}
		if (currentRepo.policy == nil) != (s.repo.policy == nil) ||
			currentRepo.policy != nil && !slices.Equal(currentRepo.policy.Protected, s.repo.policy.Protected) {
			return errRemoteRetentionStale
		}
	}
	data, err := readPrivate(s.transfer.Config, 64<<10)
	if err != nil {
		return err
	}
	if sum(data) != s.transfer.configSHA {
		return errRemoteRetentionStale
	}
	return nil
}
