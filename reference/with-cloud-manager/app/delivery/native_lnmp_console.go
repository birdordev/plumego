package delivery

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"strings"
)

type NativeLNMPConsoleTarget struct {
	Site       string                 `json:"site"`
	Version    string                 `json:"version"`
	Generation string                 `json:"generation"`
	Plan       NativeLNMPApprovalPlan `json:"plan"`
	Actions    []string               `json:"actions"`
}

func (p NativeLNMPApprovalPlan) ConsoleKey() string {
	return sum([]byte(strings.Join([]string{"native-lnmp-target-v1", p.CandidateSHA, p.CurrentSHA, p.Mode}, "\x00")))
}

func (t NativeLNMPConsoleTarget) Valid() bool {
	if !namePattern.MatchString(t.Site) || len(t.Site) > 40 || !hexDigestPattern.MatchString(t.Generation) ||
		t.Plan.CatalogGeneration != "" || len(t.Actions) == 0 || len(t.Actions) > 2 {
		return false
	}
	for i, action := range t.Actions {
		if !t.Plan.valid(t.Version, action) || i > 0 && t.Actions[i-1] >= action {
			return false
		}
	}
	return true
}

func DescribeNativeLNMPConsoleTarget(path string) (*NativeLNMPConsoleTarget, error) {
	var profile NativeLNMPReleaseProfile
	if err := DecodeFile(path, &profile); err != nil {
		return nil, err
	}
	if len(profile.ConsoleActions) == 0 {
		return nil, nil
	}
	if runtime.GOOS != "linux" || profile.ReloadNginx && profile.Current == nil {
		return nil, errLNMPRelease
	}
	candidate, _, err := profile.Candidate.inspect()
	if err != nil {
		return nil, err
	}
	var previousVersion string
	if profile.Current != nil {
		previous, _, err := profile.Current.inspect()
		if err != nil {
			return nil, err
		}
		if previous.Name != candidate.Name {
			return nil, errLNMPRelease
		}
		previousVersion = previous.Version
	}
	plan, err := profile.describeApproval(previousVersion)
	if err != nil {
		return nil, err
	}
	generation, err := profile.consoleGeneration()
	if err != nil {
		return nil, err
	}
	target := NativeLNMPConsoleTarget{Site: candidate.Name, Version: candidate.Version, Plan: plan,
		Generation: generation, Actions: slices.Clone(profile.ConsoleActions)}
	if !target.Valid() {
		return nil, errLNMPRelease
	}
	return &target, nil
}

func (p NativeLNMPReleaseProfile) consoleGeneration() (string, error) {
	body, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return sum(append([]byte("native-lnmp-console-v1\x00"), body...)), nil
}

func PlanNativeLNMPConsoleApproval(ctx context.Context, path, action, generation string) (NativeLNMPApproval, error) {
	if !hexDigestPattern.MatchString(generation) {
		return NativeLNMPApproval{}, errLNMPRelease
	}
	plan, _, _, err := runNativeLNMPApproval(ctx, path, action, generation, nil, false, nil)
	return plan, err
}
