package commands

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

type migrationVerificationPolicy struct {
	Version           int       `json:"version"`
	Tenant            string    `json:"tenant"`
	Project           string    `json:"project"`
	Site              string    `json:"site"`
	VM                string    `json:"vm_id"`
	Migration         string    `json:"migration_id"`
	SourceHost        string    `json:"source_host"`
	SourceUUID        string    `json:"source_uuid"`
	TargetHost        string    `json:"target_host"`
	TargetUUID        string    `json:"target_uuid"`
	APIBase           string    `json:"api_base"`
	APIRevision       string    `json:"api_revision"`
	ReviewerPublicKey string    `json:"reviewer_public_key"`
	From              time.Time `json:"from"`
	Until             time.Time `json:"until"`
	IntegritySHA256   string    `json:"integrity_sha256"`
	MaxSampleGapMS    int64     `json:"max_sample_gap_ms"`
	MaxSuccessGapMS   int64     `json:"max_success_gap_ms"`
}

type signedMigrationMeasurements struct {
	Version      int             `json:"version"`
	PolicySHA256 string          `json:"policy_sha256"`
	Revision     int64           `json:"migration_revision"`
	Trace        releaseArtifact `json:"trace"`
	Before       releaseArtifact `json:"integrity_before"`
	BeforeAt     time.Time       `json:"integrity_before_at"`
	After        releaseArtifact `json:"integrity_after"`
	AfterAt      time.Time       `json:"integrity_after_at"`
	Rollback     releaseArtifact `json:"rollback"`
}

type migrationTrace struct {
	Version   int               `json:"version"`
	VM        string            `json:"vm_id"`
	Migration string            `json:"migration_id"`
	Samples   []migrationSample `json:"samples"`
}

type migrationSample struct {
	At         time.Time `json:"at"`
	Successful *bool     `json:"ok"`
}

type migrationTraceSummary struct {
	From                time.Time `json:"from"`
	Through             time.Time `json:"through"`
	Samples             int       `json:"samples"`
	Failed              int       `json:"failed_samples"`
	LargestSampleGapMS  int64     `json:"largest_sample_gap_ms"`
	LargestSuccessGapMS int64     `json:"largest_success_gap_ms"`
}

func readMigrationVerificationPolicy(raw []byte, base *url.URL, tenant, project string) (migrationVerificationPolicy, ed25519.PublicKey, error) {
	var p migrationVerificationPolicy
	invalid := errors.New("invalid live migration verification policy or scope")
	if !models.DecodeUniqueJSONObject(raw, &p, true) || p.Version != 1 || p.Tenant != tenant || p.Project != project ||
		!releaseIdentifier(p.Site) || !releaseIdentifier(p.Migration) || !releaseIdentifier(p.SourceHost) ||
		!releaseIdentifier(p.TargetHost) || p.SourceHost == p.TargetHost ||
		!validMigrationUUID(p.VM) || !validMigrationUUID(p.SourceUUID) || !validMigrationUUID(p.TargetUUID) ||
		p.SourceUUID == p.TargetUUID || !models.ValidBuildRevision(p.APIRevision) ||
		!validReleaseHex(p.IntegritySHA256, sha256.Size) || p.From.IsZero() || !p.From.Before(p.Until) ||
		p.Until.After(time.Now()) || p.MaxSampleGapMS <= 0 || p.MaxSampleGapMS > p.MaxSuccessGapMS ||
		p.MaxSuccessGapMS > min(int64(p.Until.Sub(p.From)/time.Millisecond), int64((24*time.Hour)/time.Millisecond)) {
		return p, nil, invalid
	}
	origin, err := projecthttp.BaseURL(p.APIBase)
	key, keyErr := hex.DecodeString(p.ReviewerPublicKey)
	if err != nil || strings.TrimSuffix(origin.String(), "/") != strings.TrimSuffix(base.String(), "/") ||
		keyErr != nil || len(key) != ed25519.PublicKeySize {
		return p, nil, invalid
	}
	return p, ed25519.PublicKey(key), nil
}

func validMigrationUUID(value string) bool {
	return len(value) == 36 && value[8] == '-' && value[13] == '-' && value[18] == '-' && value[23] == '-' &&
		validReleaseHex(strings.ReplaceAll(value, "-", ""), 16)
}

func (e signedMigrationMeasurements) valid(policyHash, integrityHash string) bool {
	if e.Version != 1 || e.PolicySHA256 != policyHash || e.Revision < 1 || e.BeforeAt.IsZero() || !e.BeforeAt.Before(e.AfterAt) ||
		e.Before.SHA256 != integrityHash || e.After.SHA256 != integrityHash {
		return false
	}
	seen := make(map[string]bool, 4)
	for _, artifact := range []releaseArtifact{e.Trace, e.Before, e.After, e.Rollback} {
		if !artifact.valid() || seen[artifact.Path] {
			return false
		}
		seen[artifact.Path] = true
	}
	return true
}

func summarizeMigrationTrace(raw []byte, policy migrationVerificationPolicy, dispatched, completed time.Time) (migrationTraceSummary, error) {
	var trace migrationTrace
	var summary migrationTraceSummary
	if !models.DecodeUniqueJSONObject(raw, &trace, true) || trace.Version != 1 || trace.VM != policy.VM ||
		trace.Migration != policy.Migration || len(trace.Samples) < 2 {
		return summary, errors.New("invalid or mismatched live migration probe trace")
	}
	first, last := trace.Samples[0], trace.Samples[len(trace.Samples)-1]
	if first.Successful == nil || !*first.Successful || last.Successful == nil || !*last.Successful ||
		first.At.Before(policy.From) || last.At.After(policy.Until) ||
		first.At.After(dispatched) || last.At.Before(completed) {
		return summary, errors.New("successful probes do not bracket the migration handoff")
	}
	summary = migrationTraceSummary{From: first.At, Through: last.At, Samples: len(trace.Samples)}
	lastSample, lastSuccess := first.At, first.At
	var sampleGap, successGap time.Duration
	for _, sample := range trace.Samples[1:] {
		if sample.Successful == nil || !lastSample.Before(sample.At) {
			return migrationTraceSummary{}, errors.New("migration probes must be explicit and strictly ordered")
		}
		sampleGap = max(sampleGap, sample.At.Sub(lastSample))
		lastSample = sample.At
		if *sample.Successful {
			successGap = max(successGap, sample.At.Sub(lastSuccess))
			lastSuccess = sample.At
		} else {
			summary.Failed++
		}
	}
	if sampleGap > time.Duration(policy.MaxSampleGapMS)*time.Millisecond {
		return migrationTraceSummary{}, errors.New("migration probe trace has a sampling gap")
	}
	if successGap > time.Duration(policy.MaxSuccessGapMS)*time.Millisecond {
		return migrationTraceSummary{}, errors.New("migration probe success gap exceeds the approved bound")
	}
	summary.LargestSampleGapMS = int64((sampleGap + time.Millisecond - 1) / time.Millisecond)
	summary.LargestSuccessGapMS = int64((successGap + time.Millisecond - 1) / time.Millisecond)
	return summary, nil
}
