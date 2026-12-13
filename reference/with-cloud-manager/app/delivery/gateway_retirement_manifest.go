package delivery

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

type GatewayRetirementManifest struct {
	Application       string    `json:"application"`
	Release           string    `json:"release"`
	Domains           []string  `json:"domains"`
	RecoveryPoint     string    `json:"recovery_point"`
	RecoverySHA       string    `json:"recovery_sha256"`
	ProtectUntil      time.Time `json:"protect_until"`
	Reclaim           bool      `json:"reclaim_runtime"`
	CatalogGeneration string    `json:"catalog_generation,omitempty"`
	NativeInvocations []string  `json:"native_invocation_sha256,omitempty"`
	ReclaimTreeSHA    string    `json:"native_reclaim_tree_sha256,omitempty"`
}

func (g *Gateway) describeRetirement(invocations []string, reclaimTree string) (string, error) {
	r := g.profile.Retirement
	if r == nil || r.ProtectUntil == nil {
		return "", nil
	}
	workload := g.retirementWorkload()
	body, err := json.Marshal(GatewayRetirementManifest{
		Application: workload.Project, Release: workload.Version,
		Domains: g.profile.RetireDomains, RecoveryPoint: r.RecoveryPoint, RecoverySHA: r.RecoverySHA256,
		ProtectUntil: r.ProtectUntil.UTC(), Reclaim: r.ReclaimRuntime, CatalogGeneration: g.retirementCatalogGeneration,
		NativeInvocations: invocations, ReclaimTreeSHA: reclaimTree,
	})
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func ParseGatewayRetirementManifest(raw string) (GatewayRetirementManifest, error) {
	var m GatewayRetirementManifest
	if len(raw) > 8<<10 {
		return m, errGatewayRetirement
	}
	if err := decodeSiteJSON([]byte(raw), &m); err != nil {
		return m, err
	}
	if !namePattern.MatchString(m.Application) || !versionPattern.MatchString(m.Release) ||
		!namePattern.MatchString(m.RecoveryPoint) || !hexDigestPattern.MatchString(m.RecoverySHA) ||
		!validRecoveryProtectionDeadline(m.ProtectUntil) ||
		m.CatalogGeneration != "" && !hexDigestPattern.MatchString(m.CatalogGeneration) || !validRetirementDomains(m.Domains) {
		return m, errGatewayRetirement
	}
	if m.NativeInvocations != nil && (m.Reclaim || len(m.NativeInvocations) != 3 ||
		slices.ContainsFunc(m.NativeInvocations, func(s string) bool { return !hexDigestPattern.MatchString(s) })) {
		return m, errGatewayRetirement
	}
	if m.ReclaimTreeSHA != "" && (m.NativeInvocations == nil || !hexDigestPattern.MatchString(m.ReclaimTreeSHA)) {
		return m, errGatewayRetirement
	}
	m.ProtectUntil = m.ProtectUntil.UTC()
	body, err := json.Marshal(m)
	if err != nil {
		return m, err
	}
	if string(body) != raw {
		return m, errGatewayRetirement
	}
	return m, nil
}

func GatewayRetirementFingerprint(gateway, version, artifact, baseline, manifest string) string {
	return sum([]byte(strings.Join([]string{"site-gateway-retirement-v1", gateway, version, artifact, baseline, manifest}, "\x00")))
}

func validRetirementDomains(domains []string) bool {
	if len(domains) == 0 || len(domains) > 24 || !slices.IsSorted(domains) {
		return false
	}
	for i, domain := range domains {
		if !validDomain(domain) || i > 0 && domains[i-1] == domain {
			return false
		}
	}
	return true
}
