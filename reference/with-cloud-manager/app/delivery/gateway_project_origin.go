package delivery

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// GatewayProjectBinding 引用站点登记的原生项目版本和固定制品。
type GatewayProjectBinding struct {
	Profile        string `json:"profile"`
	ArtifactSHA256 string `json:"artifact_sha256"`
	FragmentSHA256 string `json:"fragment_sha256"`
}

// GatewayProjectOrigin 是审批可见的项目后端和运行代次。
type GatewayProjectOrigin struct {
	Domain         string `json:"domain"`
	Project        string `json:"project"`
	Version        string `json:"version"`
	RevisionSHA256 string `json:"revision_sha256"`
}

func ValidGatewayProjectOrigins(origins []GatewayProjectOrigin) bool {
	if len(origins) > 24 {
		return false
	}
	for i, origin := range origins {
		if !validDomain(origin.Domain) || !ValidNativeProjectName(origin.Project) || !versionPattern.MatchString(origin.Version) ||
			!hexDigestPattern.MatchString(origin.RevisionSHA256) || i != 0 && origins[i-1].Domain >= origin.Domain {
			return false
		}
	}
	return true
}

func GatewayProjectOriginsSHA(origins []GatewayProjectOrigin) string {
	if len(origins) == 0 {
		return ""
	}
	values := make([]string, 0, 4*len(origins)+1)
	values = append(values, "plumego-gateway-project-origins-v1")
	for _, origin := range origins {
		values = append(values, origin.Domain, origin.Project, origin.Version, origin.RevisionSHA256)
	}
	return sum([]byte(strings.Join(values, "\x00")))
}

type gatewayProject struct {
	binding                            GatewayProjectBinding
	name, version, healthPath, journal string
	port                               int
}

func (b GatewayProjectBinding) checkProfile() error {
	if !validUnitPath(b.Profile) || !hexDigestPattern.MatchString(b.ArtifactSHA256) || !hexDigestPattern.MatchString(b.FragmentSHA256) {
		return errProjectRelease
	}
	if err := verifyNativeReclaimOwnedPath(filepath.Dir(b.Profile)); err != nil {
		return err
	}
	info, err := os.Lstat(b.Profile)
	if err != nil || !info.Mode().IsRegular() || !lnmpRootOwned(info) || info.Mode().Perm()&0077 != 0 {
		return errors.Join(errProjectRelease, err)
	}
	return nil
}

func loadGatewayProject(binding GatewayProjectBinding) (*gatewayProject, error) {
	if err := binding.checkProfile(); err != nil {
		return nil, err
	}
	native, err := inspectProjectCandidate(binding.Profile)
	if err != nil || !binding.matches(native) {
		return nil, errors.Join(errProjectRelease, err)
	}
	if err := verifyNativeReclaimOwnedPath(native.Journal); err != nil {
		return nil, err
	}
	probe, err := url.Parse(native.ReadinessURL)
	if err != nil || probe.Hostname() != "127.0.0.1" || !strings.HasPrefix(probe.Path, "/") || probe.EscapedPath() != probe.Path {
		return nil, errors.Join(errProjectRelease, err)
	}
	port, err := strconv.Atoi(probe.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.Join(errProjectRelease, err)
	}
	return &gatewayProject{binding: binding, name: native.Name, version: native.Version, healthPath: probe.EscapedPath(),
		journal: native.Journal, port: port}, nil
}

func (b GatewayProjectBinding) matches(native nativeRelease) bool {
	return native.artifact == b.ArtifactSHA256 && native.unit.SHA256 == b.FragmentSHA256 && native.ReadinessURL != ""
}

func (p gatewayProject) revision(ctx context.Context, readiness bool) (string, error) {
	if err := p.binding.checkProfile(); err != nil {
		return "", err
	}
	// 预检与写入都重新读取宿主实际制品，执行后读回可以只比对配置和运行代次。
	var native nativeRelease
	var err error
	if readiness {
		native, err = loadProjectRelease(ctx, p.binding.Profile)
	} else {
		native, err = inspectProjectCandidate(p.binding.Profile)
	}
	if err != nil || !p.binding.matches(native) || native.Journal != p.journal {
		return "", errors.Join(ErrProjectReleaseIneligible, err)
	}
	if retired, err := ProjectRetired(p.name); err != nil || retired {
		return "", errors.Join(ErrProjectReleaseIneligible, err)
	}
	service := native.service(native.unit.SHA256)
	before, err := service.state(ctx)
	if err != nil || before.Active != "active" || before.Detail != "running" || before.Invocation == "" {
		return "", errors.Join(ErrProjectReleaseIneligible, err)
	}
	if readiness {
		if !awaitProjectReadiness(ctx, native.ReadinessURL, 3*time.Second) {
			return "", ErrProjectReleaseIneligible
		}
		after, err := service.state(ctx)
		if err != nil || before != after {
			return "", errors.Join(ErrProjectReleaseIneligible, err)
		}
	}
	return sum([]byte(native.boot + "\x00" + before.Invocation + "\x00" + native.artifact)), nil
}

type gatewayProjectGuard struct {
	locks []*os.File
}

func (g gatewayProjectGuard) close() error {
	var err error
	for _, lock := range slices.Backward(g.locks) {
		err = errors.Join(err, lock.Close())
	}
	return err
}

func (g *Gateway) lockProjectOrigins(ctx context.Context) (gatewayProjectGuard, error) {
	var journals []string
	for _, site := range g.sites {
		if site.project != nil {
			journals = append(journals, site.project.journal)
		}
	}
	slices.Sort(journals)
	var guard gatewayProjectGuard
	for _, journal := range slices.Compact(journals) {
		if err := verifyNativeReclaimOwnedPath(journal); err != nil {
			return gatewayProjectGuard{}, errors.Join(err, guard.close())
		}
		root, lock, err := lockDeliveryDirectory(ctx, journal, errProjectRelease)
		if err != nil {
			return gatewayProjectGuard{}, errors.Join(err, guard.close())
		}
		guard.locks = append(guard.locks, lock)
		if err := root.Close(); err != nil {
			return gatewayProjectGuard{}, errors.Join(err, guard.close())
		}
	}
	return guard, nil
}

func (g *Gateway) projectOrigins(ctx context.Context, readiness bool) ([]GatewayProjectOrigin, error) {
	var origins []GatewayProjectOrigin
	revisions := make(map[GatewayProjectBinding]string)
	for _, site := range g.sites {
		if site.project == nil {
			continue
		}
		p := site.project
		revision, ok := revisions[p.binding]
		if !ok {
			var err error
			revision, err = p.revision(ctx, readiness)
			if err != nil {
				return nil, restorePhase("project_origin", err)
			}
			revisions[p.binding] = revision
		}
		origins = append(origins, GatewayProjectOrigin{Domain: site.domain, Project: p.name, Version: p.version, RevisionSHA256: revision})
	}
	return origins, nil
}
