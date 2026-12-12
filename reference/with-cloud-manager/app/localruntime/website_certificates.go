package localruntime

import (
	"net"
	"regexp"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

const (
	WebsiteCertificatesMigration = "0409_local_website_certificates"
	maxCertificateSources        = 8
	maxCertificateSites          = 24
	defaultCertificateHours      = 168
)

var websiteCertificateSourceName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
var websiteCertificateDNSLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

type websiteCertificateSource struct {
	Name         string `json:"name"`
	Profile      string `json:"profile"`
	MinimumHours int    `json:"minimum_hours,omitempty"`
}

func (s websiteCertificateSource) minimumHours() int {
	if s.MinimumHours == 0 {
		return defaultCertificateHours
	}
	return s.MinimumHours
}

func validWebsiteCertificateSources(sources []websiteCertificateSource) bool {
	if len(sources) > maxCertificateSources {
		return false
	}
	seen := make(map[string]bool, len(sources))
	for _, source := range sources {
		if seen[source.Name] || !websiteCertificateSourceName.MatchString(source.Name) || !cleanAbsolute(source.Profile) ||
			source.MinimumHours < 0 || source.MinimumHours > 90*24 {
			return false
		}
		seen[source.Name] = true
	}
	return true
}

type WebsiteCertificateReport struct {
	ObservedAt   time.Time                    `json:"observed_at"`
	Sites        []delivery.GatewaySiteStatus `json:"sites"`
	Source       string                       `json:"source"`
	Gateway      string                       `json:"gateway,omitempty"`
	Version      string                       `json:"version,omitempty"`
	MinimumHours int                          `json:"minimum_hours"`
	Available    *bool                        `json:"available"`
}

type WebsiteCertificateObservation struct {
	LastAttempt  time.Time                    `json:"last_attempt"`
	CheckedAt    *time.Time                   `json:"checked_at,omitempty"`
	Sites        []delivery.GatewaySiteStatus `json:"sites"`
	Source       string                       `json:"source"`
	Gateway      string                       `json:"gateway,omitempty"`
	Version      string                       `json:"version,omitempty"`
	State        string                       `json:"state"`
	MinimumHours int                          `json:"minimum_hours"`
}

func (r WebsiteCertificateReport) valid(now time.Time) bool {
	if r.Available == nil || !websiteCertificateSourceName.MatchString(r.Source) ||
		r.MinimumHours < 1 || r.MinimumHours > 90*24 || r.ObservedAt.Before(now.Add(-90*time.Second)) ||
		r.ObservedAt.After(now.Add(15*time.Second)) || r.ObservedAt.Nanosecond() != 0 {
		return false
	}
	if !*r.Available {
		return r.Gateway == "" && r.Version == "" && len(r.Sites) == 0
	}
	if !validLabel.MatchString(r.Gateway) || !validLabel.MatchString(r.Version) || r.Sites == nil || len(r.Sites) > maxCertificateSites {
		return false
	}
	seen := make(map[string]bool, len(r.Sites))
	for _, site := range r.Sites {
		if seen[site.Domain] || !validWebsiteCertificateDomain(site.Domain) || !validWebsiteCertificateSite(site, r.ObservedAt) {
			return false
		}
		seen[site.Domain] = true
	}
	return true
}

func validWebsiteCertificateDomain(domain string) bool {
	if len(domain) > 253 || !strings.Contains(domain, ".") || net.ParseIP(domain) != nil {
		return false
	}
	for label := range strings.SplitSeq(domain, ".") {
		if !websiteCertificateDNSLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validWebsiteCertificateSite(site delivery.GatewaySiteStatus, observed time.Time) bool {
	switch site.TLS {
	case "unavailable":
		return site.ExpiresAt == nil && site.CertificateSHA256 == "" && site.HTTPStatus == 0
	case "valid", "expires_soon":
		return site.ExpiresAt != nil && site.ExpiresAt.After(observed.Add(-3*time.Minute)) &&
			site.ExpiresAt.Year() <= 9999 && validSHA(site.CertificateSHA256) &&
			site.HTTPStatus >= 100 && site.HTTPStatus <= 999
	default:
		return false
	}
}
