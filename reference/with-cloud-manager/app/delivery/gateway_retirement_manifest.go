package delivery

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

type GatewayRetirementManifest struct {
	Application   string    `json:"application"`
	Release       string    `json:"release"`
	Domains       []string  `json:"domains"`
	RecoveryPoint string    `json:"recovery_point"`
	RecoverySHA   string    `json:"recovery_sha256"`
	ProtectUntil  time.Time `json:"protect_until"`
	Reclaim       bool      `json:"reclaim_runtime"`
}

func (g *Gateway) describeRetirement() (string, error) {
	r := g.profile.Retirement
	if r == nil || r.ProtectUntil == nil {
		return "", nil
	}
	body, err := json.Marshal(GatewayRetirementManifest{
		Application: g.retiring.Application.Name, Release: g.retiring.Application.Version,
		Domains: g.profile.RetireDomains, RecoveryPoint: r.RecoveryPoint, RecoverySHA: r.RecoverySHA256,
		ProtectUntil: r.ProtectUntil.UTC(), Reclaim: r.ReclaimRuntime,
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
		!validRecoveryProtectionDeadline(m.ProtectUntil) || len(m.Domains) == 0 || len(m.Domains) > 24 || !slices.IsSorted(m.Domains) {
		return m, errGatewayRetirement
	}
	for i, domain := range m.Domains {
		if !validDomain(domain) || i > 0 && m.Domains[i-1] == domain {
			return m, errGatewayRetirement
		}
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
