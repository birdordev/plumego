package delivery

import (
	"encoding/json"
	"errors"
	"time"
)

type SiteRecoveryDrillTarget struct {
	Name       string                   `json:"name"`
	Version    string                   `json:"version"`
	Generation string                   `json:"generation"`
	Recovery   SiteRecoveryDrillSummary `json:"recovery"`
}

func (t SiteRecoveryDrillTarget) ConsoleKey() string {
	return sum([]byte("site-recovery-target-v1\x00" + t.Name + "\x00" + t.Version))
}

func (t SiteRecoveryDrillTarget) Valid() bool {
	s := t.Recovery
	return namePattern.MatchString(t.Name) && versionPattern.MatchString(t.Version) &&
		namePattern.MatchString(s.PointID) && hexDigestPattern.MatchString(s.PointSHA256) &&
		hexDigestPattern.MatchString(t.Generation) && s.CatalogGeneration == "" && !s.FailureAt.IsZero() &&
		s.MaxRPOMS >= 0 && s.MaxRTOMS > 0 && (s.Mode == "" || s.Mode == NativeRecoveryDrillMode) &&
		s.ProtectionValid()
}

func (p SiteRecoveryDrillPlan) ConsoleTarget() SiteRecoveryDrillTarget {
	return siteRecoveryTarget(p.Name, p.Version, p.Summary)
}

func siteRecoveryTarget(name, version string, summary SiteRecoveryDrillSummary) SiteRecoveryDrillTarget {
	generation := summary.CatalogGeneration
	summary.CatalogGeneration = ""
	return SiteRecoveryDrillTarget{Name: name, Version: version, Generation: generation, Recovery: summary}
}

func SiteRecoveryConsoleFingerprint(artifact, baseline, generation string) string {
	return sum([]byte("site-recovery-console-v1\x00" + artifact + "\x00" + baseline + "\x00" + generation))
}

func DescribeSiteRecoveryDrill(path string) (*SiteRecoveryDrillTarget, error) {
	var profile SiteRecoveryDrillProfile
	if err := DecodeFile(path, &profile); err != nil || !profile.ConsoleRecovery {
		return nil, err
	}
	profile.FailureAt = profile.FailureAt.UTC()
	if !profile.valid(time.Now()) {
		return nil, errRecoveryDrill
	}
	profile.ProtectUntil = profile.ProtectUntil.UTC()
	if !profile.recoverySummary().ProtectionCurrent(time.Now()) {
		return nil, nil
	}
	summary, err := profile.consoleSummary()
	if err != nil {
		return nil, err
	}
	target := siteRecoveryTarget(profile.Name, profile.Version, summary)
	return &target, nil
}

func (profile SiteRecoveryDrillProfile) consoleSummary() (SiteRecoveryDrillSummary, error) {
	profile.ConsoleRecovery = false
	body, err := json.Marshal(profile)
	if err != nil {
		return SiteRecoveryDrillSummary{}, err
	}
	summary := profile.recoverySummary()
	summary.CatalogGeneration = sum([]byte("site-recovery-catalog-v1\x00" + string(body)))
	return summary, nil
}

func (d siteRecoveryDrill) consolePlan() (SiteRecoveryDrillPlan, error) {
	summary, err := d.profile.consoleSummary()
	if err != nil {
		return SiteRecoveryDrillPlan{}, err
	}
	plan := SiteRecoveryDrillPlan{RestoreIntent: d.approval, Summary: summary}
	plan.SHA256 = SiteRecoveryConsoleFingerprint(plan.ArtifactSHA256, plan.BaselineSHA256, plan.Summary.CatalogGeneration)
	return plan, nil
}

func (d siteRecoveryDrill) approvedPlan(console, execute bool) (SiteRecoveryDrillPlan, error) {
	if execute && console != d.profile.ConsoleRecovery {
		return SiteRecoveryDrillPlan{}, errRecoveryDrill
	}
	if console {
		return d.consolePlan()
	}
	return d.plan(), nil
}

func checkSiteRecoveryEnrollment(path string, expected SiteRecoveryDrillTarget) error {
	current, err := DescribeSiteRecoveryDrill(path)
	if err != nil || current == nil || *current != expected {
		return errors.Join(errRecoveryDrill, err)
	}
	return nil
}
