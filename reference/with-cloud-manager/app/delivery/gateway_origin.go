package delivery

import (
	"context"
	"errors"
	"net/http"
	"os"
	"runtime"
	"slices"
)

type gatewayNativeLNMP struct {
	bundle NativeLNMPReleaseBundle
	site   NativeLNMPProfile
}

func loadGatewaySite(binding SiteBinding) (gatewaySite, error) {
	origin := gatewaySite{domain: binding.Domain}
	if binding.NativeProject != nil {
		if runtime.GOOS != "linux" || os.Geteuid() != 0 {
			return origin, errors.New("native project origins require a Linux systemd host with root access")
		}
		project, err := loadGatewayProject(*binding.NativeProject)
		origin.project = project
		return origin, err
	}
	if binding.NativeLNMP == nil {
		bundle, err := ReadComposeBundle(binding.Bundle)
		origin.bundle = bundle
		return origin, err
	}
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return origin, errors.New("native LNMP sites require a Linux systemd host with root access")
	}
	site, _, err := binding.NativeLNMP.inspect()
	if err != nil {
		return origin, err
	}
	origin.native = &gatewayNativeLNMP{bundle: *binding.NativeLNMP, site: site}
	return origin, nil
}

func (s gatewaySite) port() int {
	if s.project != nil {
		return s.project.port
	}
	if s.native != nil {
		return s.native.site.WebPort
	}
	return s.bundle.Target.Port
}

func (s gatewaySite) name() string {
	if s.project != nil {
		return s.project.name
	}
	if s.native != nil {
		return s.native.site.Name
	}
	return s.bundle.Application.Name
}

func (s gatewaySite) healthPath() string {
	if s.project != nil {
		return s.project.healthPath
	}
	if s.native != nil {
		return "/readyz"
	}
	return s.bundle.Application.HealthPath
}

func (s gatewaySite) appendFingerprint(values []string) []string {
	if s.project != nil {
		b := s.project.binding
		return append(values, s.domain, "native-project", b.Profile, b.ArtifactSHA256, b.FragmentSHA256, s.healthPath())
	}
	if s.native != nil {
		return append(values, s.domain, "native-lnmp", s.native.bundle.SHA256, s.healthPath())
	}
	return append(values, s.domain, s.bundle.SHA256, s.healthPath())
}

func (s gatewaySite) conflicts(other gatewaySite) bool {
	if s.project != nil && other.project != nil {
		return s.project.binding != other.project.binding &&
			(s.project.name == other.project.name || s.port() == other.port())
	}
	if s.project != nil && other.native == nil || other.project != nil && s.native == nil {
		return s.port() == other.port()
	}
	switch {
	case s.native != nil && other.native != nil:
		if s.native.bundle == other.native.bundle {
			return false
		}
		left, right := s.native.site, other.native.site
		return left.Name == right.Name || left.WebPort == right.WebPort ||
			left.WebPort == right.MySQLPort || left.MySQLPort == right.WebPort || left.MySQLPort == right.MySQLPort
	case s.native != nil:
		return s.port() == other.port() || s.native.site.MySQLPort == other.port()
	case other.native != nil:
		return other.conflicts(s)
	default:
		return false
	}
}

func (s gatewaySite) matchesOriginRevision(header http.Header) bool {
	return s.native == nil || !s.native.site.NginxReload ||
		slices.Equal(header.Values(lnmpNginxRevisionHeader), []string{s.native.site.nginxRevision()})
}

type gatewayNativeGuard struct {
	units *os.Root
	lock  *os.File
}

func (g gatewayNativeGuard) close() error {
	if g.units == nil {
		return nil
	}
	return errors.Join(g.lock.Close(), g.units.Close())
}

func (g *Gateway) verifyNativeOrigins(ctx context.Context, units *os.Root) (gatewayNativeGuard, error) {
	var guard gatewayNativeGuard
	var verified []NativeLNMPReleaseBundle
	for _, site := range g.sites {
		if site.native == nil || slices.Contains(verified, site.native.bundle) {
			continue
		}
		if units == nil {
			root, lock, err := openLNMPSystemUnits(ctx)
			if err != nil {
				return gatewayNativeGuard{}, err
			}
			guard = gatewayNativeGuard{units: root, lock: lock}
			units = root
		}
		if err := site.native.verify(ctx, units); err != nil {
			return gatewayNativeGuard{}, errors.Join(err, guard.close())
		}
		verified = append(verified, site.native.bundle)
	}
	return guard, nil
}

func (s gatewaySite) checkOrigin(ctx context.Context) error {
	if s.project != nil {
		_, err := s.project.revision(ctx, true)
		return restorePhase("project_origin", err)
	}
	if s.native == nil {
		_, err := CheckHealth(ctx, s.bundle)
		return err
	}
	units, lock, err := openLNMPSystemUnits(ctx)
	if err != nil {
		return err
	}
	guard := gatewayNativeGuard{units: units, lock: lock}
	return errors.Join(s.native.verify(ctx, units), guard.close())
}

func (n gatewayNativeLNMP) verify(ctx context.Context, units *os.Root) error {
	release, err := n.bundle.load(ctx)
	if err != nil {
		return &OperationPhaseError{Phase: "site_origin", Err: err}
	}
	if err := release.verifyActive(ctx, units); err != nil {
		return &OperationPhaseError{Phase: "site_origin", Err: err}
	}
	return nil
}
