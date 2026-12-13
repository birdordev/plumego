package delivery

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"
)

const maxConsoleRecoveryPoints = 16

type GatewayRetirementTarget struct {
	MinProtectUntil *time.Time              `json:"min_protect_until,omitempty"`
	Name            string                  `json:"name"`
	Version         string                  `json:"version"`
	Generation      string                  `json:"generation"`
	Application     string                  `json:"application"`
	Release         string                  `json:"release"`
	Domains         []string                `json:"domains"`
	RecoveryPoints  []GatewayRecoveryOption `json:"recovery_points"`
	ReclaimRuntime  bool                    `json:"reclaim_runtime"`
}

type GatewayRecoveryOption struct {
	WindowEnd time.Time `json:"window_end"`
	ID        string    `json:"id"`
	SHA256    string    `json:"sha256"`
}

type GatewayRetirementSelection struct {
	ProtectUntil  time.Time `json:"protect_until"`
	Generation    string    `json:"generation"`
	RecoveryPoint string    `json:"recovery_point"`
	RecoverySHA   string    `json:"recovery_sha256"`
}

func (s GatewayRetirementSelection) Valid() bool {
	return hexDigestPattern.MatchString(s.Generation) && namePattern.MatchString(s.RecoveryPoint) &&
		hexDigestPattern.MatchString(s.RecoverySHA) && validRecoveryProtectionDeadline(s.ProtectUntil)
}

func (t GatewayRetirementTarget) Key() string { return t.Name + "/" + t.Version }

func (t GatewayRetirementTarget) Valid() bool {
	if !namePattern.MatchString(t.Name) || !versionPattern.MatchString(t.Version) ||
		!hexDigestPattern.MatchString(t.Generation) || !namePattern.MatchString(t.Application) ||
		!versionPattern.MatchString(t.Release) || !validRetirementDomains(t.Domains) ||
		len(t.RecoveryPoints) == 0 || len(t.RecoveryPoints) > maxConsoleRecoveryPoints ||
		t.MinProtectUntil != nil && !validRecoveryProtectionDeadline(*t.MinProtectUntil) {
		return false
	}
	for i, point := range t.RecoveryPoints {
		if !namePattern.MatchString(point.ID) || !hexDigestPattern.MatchString(point.SHA256) ||
			point.WindowEnd.IsZero() || i > 0 && t.RecoveryPoints[i-1].ID >= point.ID {
			return false
		}
	}
	return true
}

func (t GatewayRetirementTarget) Matches(s GatewayRetirementSelection) bool {
	return t.Generation == s.Generation && (t.MinProtectUntil == nil || !s.ProtectUntil.Before(*t.MinProtectUntil)) &&
		slices.ContainsFunc(t.RecoveryPoints, func(point GatewayRecoveryOption) bool {
			return point.ID == s.RecoveryPoint && point.SHA256 == s.RecoverySHA
		})
}

func validConsoleRecoveryPoints(points []string) bool {
	if len(points) > maxConsoleRecoveryPoints {
		return false
	}
	seen := make(map[string]struct{}, len(points))
	for _, id := range points {
		if _, duplicate := seen[id]; duplicate || !namePattern.MatchString(id) {
			return false
		}
		seen[id] = struct{}{}
	}
	return true
}

func (p GatewayProfile) ConsoleRetirementEnabled() bool {
	return p.Retirement != nil && len(p.Retirement.ConsoleRecoveryPoints) != 0
}

func (g *Gateway) consoleRetirementGeneration() string {
	ids := slices.Clone(g.profile.Retirement.ConsoleRecoveryPoints)
	slices.Sort(ids)
	return sum([]byte("console-retirement-v1\x00" + g.fingerprint("").ArtifactSHA256 + "\x00" + strings.Join(ids, "\x00")))
}

func (g *Gateway) ConsoleRetirementTarget(ctx context.Context) (_ GatewayRetirementTarget, retErr error) {
	var target GatewayRetirementTarget
	if !g.profile.ConsoleRetirementEnabled() {
		return target, errGatewayRetirement
	}
	r := g.profile.Retirement
	if err := privateDirectory(r.Repository); err != nil {
		return target, err
	}
	root, err := os.OpenRoot(r.Repository)
	if err != nil {
		return target, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	points, err := (&snapshotRepository{root: root}).recoveryPointRoot(false)
	if err != nil {
		return target, err
	}
	defer func() { retErr = errors.Join(retErr, points.Close()) }()
	workload := g.retirementWorkload()
	target = GatewayRetirementTarget{
		Name: g.profile.Name, Version: g.profile.Version, Generation: g.consoleRetirementGeneration(),
		Application: workload.Project, Release: workload.Version, Domains: slices.Clone(g.profile.RetireDomains),
		MinProtectUntil: r.ProtectUntil, ReclaimRuntime: r.ReclaimRuntime,
	}
	ids := slices.Clone(r.ConsoleRecoveryPoints)
	slices.Sort(ids)
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return GatewayRetirementTarget{}, errors.Join(retErr, err)
		}
		receipt, err := readRecoveryPoint(points, id+".json", id)
		if err != nil || !g.matchesRetirementPoint(receipt.Point) {
			retErr = errors.Join(retErr, errGatewayRetirement)
			continue
		}
		target.RecoveryPoints = append(target.RecoveryPoints, GatewayRecoveryOption{
			ID: id, SHA256: receipt.SHA256, WindowEnd: receipt.Point.WindowEnd,
		})
	}
	return target, retErr
}

func (g *Gateway) SelectConsoleRetirement(s GatewayRetirementSelection) (*Gateway, GatewayRetirementWorkload, bool, error) {
	r := g.profile.Retirement
	if !g.profile.ConsoleRetirementEnabled() || !s.Valid() || s.Generation != g.consoleRetirementGeneration() ||
		!slices.Contains(r.ConsoleRecoveryPoints, s.RecoveryPoint) || r.ProtectUntil != nil && s.ProtectUntil.Before(*r.ProtectUntil) {
		return nil, GatewayRetirementWorkload{}, false, errGatewayRetirement
	}
	copy := *g
	selected := *r
	until := s.ProtectUntil.UTC()
	selected.RecoveryPoint, selected.RecoverySHA256, selected.ProtectUntil = s.RecoveryPoint, s.RecoverySHA, &until
	copy.profile.Retirement = &selected
	copy.retirementCatalogGeneration = s.Generation
	var err error
	copy.retirementManifest, err = copy.describeRetirement(nil, "")
	if err != nil {
		return nil, GatewayRetirementWorkload{}, false, err
	}
	return &copy, copy.retirementWorkload(), selected.ReclaimRuntime, nil
}

func (g *Gateway) matchesRetirementPoint(point SiteRecoveryPoint) bool {
	if n := g.retiringNative; n != nil {
		source := point.NativeLNMP
		return source != nil && source.Name == n.site.Name && source.Version == n.site.Version &&
			source.ReleaseSHA256 == n.bundle.SHA256 && source.HostSHA256 == g.retiringHost &&
			source.MySQLSHA256 == n.site.MySQL.SHA256 && point.SourcePort == n.site.WebPort &&
			point.Database.Manifest.Database == n.site.Database
	}
	bundle := g.retiring
	return point.ComposeSHA256 == bundle.SHA256 && point.SourcePort == bundle.Target.Port &&
		point.Database.Manifest.EngineID == bundle.Target.EngineID && point.Application.HealthPath == bundle.Application.HealthPath
}

func (g *Gateway) retirementWorkload() GatewayRetirementWorkload {
	r := g.profile.Retirement
	if n := g.retiringNative; n != nil {
		return GatewayRetirementWorkload{Project: n.site.Name, Version: n.site.Version, NativeLNMP: true}
	}
	return GatewayRetirementWorkload{Project: g.retiring.Application.Name, Version: g.retiring.Application.Version,
		SHA256: r.StopSHA256, ArtifactSHA256: r.StopArtifactSHA256}
}
