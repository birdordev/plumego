package delivery

import (
	"strings"
	"testing"
)

func TestNativeLNMPReleaseGuardsDatabaseAndServiceIdentity(t *testing.T) {
	current := NativeLNMPProfile{Name: "fixture", Version: "v1", Config: "/srv/site/v1", Content: "/srv/site/current", MySQLData: "/srv/mysql",
		WebPort: 8080, MySQLPort: 3308, MySQL: NativeLNMPBinary{Path: "/usr/sbin/mysqld"}, PHP: NativeLNMPBinary{Path: "/opt/php1/php-fpm"}}
	candidate := current
	candidate.Config, candidate.Content, candidate.Version = "/srv/site/v2", "/srv/site/candidate", "v2"
	candidate.PHP, candidate.PHPINI = NativeLNMPBinary{Path: "/opt/php2/php-fpm"}, &NativeLNMPBinary{Path: "/opt/php2/php.ini"}
	candidate.StructuredAccessLog = true
	if !compatibleLNMPRelease(candidate, current) {
		t.Fatal("independent PHP runtime and content release was rejected")
	}
	for _, change := range []func(*NativeLNMPProfile){
		func(p *NativeLNMPProfile) { p.MySQL.Path = "/opt/mysql/mysqld" },
		func(p *NativeLNMPProfile) { p.MySQLData = "/srv/other-data" },
		func(p *NativeLNMPProfile) { p.WebPort++ },
		func(p *NativeLNMPProfile) { p.Config = current.Config },
	} {
		invalid := candidate
		change(&invalid)
		if compatibleLNMPRelease(invalid, current) {
			t.Fatal("unrelated DB, endpoint or overlapping config was admitted")
		}
	}
}

func TestNativeLNMPNginxReloadGuardsInstalledUnitContract(t *testing.T) {
	current := NativeLNMPProfile{Name: "fixture", Version: "v1", Config: "/srv/config", Content: "/srv/content/v1",
		SiteUser: "www-data", MySQLUser: "mysql", WebPort: 8080, MySQLPort: 3308, NginxReload: true,
		Nginx: NativeLNMPBinary{Path: "/usr/sbin/nginx"}, PHPINI: &NativeLNMPBinary{Path: "/etc/php/8.4/fpm/php.ini"}}
	candidate := current
	candidate.Version, candidate.Content = "v2", "/srv/content/v2"
	ini := *current.PHPINI
	candidate.PHPINI = &ini
	release := func(p NativeLNMPProfile) nativeLNMPRelease {
		return nativeLNMPRelease{site: p, files: p.render(),
			units: []string{"plumego-lnmp-fixture-mysql.service", "plumego-lnmp-fixture-php.service", "plumego-lnmp-fixture-nginx.service"}}
	}
	previous := release(current)
	if !compatibleLNMPNginxReload(release(candidate), previous) {
		t.Fatal("content-only configuration change was rejected")
	}
	conf := release(candidate).files["nginx.conf"]
	if !strings.Contains(conf, "fastcgi_hide_header "+lnmpNginxRevisionHeader+";") ||
		!strings.Contains(conf, "add_header "+lnmpNginxRevisionHeader+" "+candidate.nginxRevision()+" always;") ||
		candidate.nginxRevision() == current.nginxRevision() {
		t.Fatal("candidate readiness does not bind the new configuration")
	}
	for name, change := range map[string]func(*NativeLNMPProfile){
		"no-reload-marker": func(p *NativeLNMPProfile) { p.NginxReload = false },
		"config-location":  func(p *NativeLNMPProfile) { p.Config += "/other" },
		"php-configuration": func(p *NativeLNMPProfile) {
			p.PHPINI = &NativeLNMPBinary{Path: "/etc/other/php.ini"}
		},
		"nginx-binary": func(p *NativeLNMPProfile) { p.Nginx.Path += "-new" },
		"database":     func(p *NativeLNMPProfile) { p.MySQLPort++ },
		"access-log":   func(p *NativeLNMPProfile) { p.StructuredAccessLog = true },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := candidate
			change(&invalid)
			if compatibleLNMPNginxReload(release(invalid), previous) {
				t.Fatal("changed service identity or unmanaged configuration was admitted")
			}
		})
	}
}

func TestNginxRevisionContinuation(t *testing.T) {
	for _, tc := range []struct {
		status  int
		headers []string
		staged  string
		ok      bool
	}{
		{204, []string{"old"}, "new", true},
		{503, []string{"old"}, "new", false},
		{503, []string{"new"}, "new", true},
		{503, []string{"new"}, "", false},
		{200, []string{"new"}, "", false},
		{200, []string{"old", "new"}, "new", false},
		{200, []string{"new", "new"}, "new", false},
		{200, []string{"other"}, "new", false},
		{200, nil, "new", false},
	} {
		if err := checkNginxRevision(tc.status, tc.headers, "old", tc.staged); (err == nil) != tc.ok {
			t.Errorf("revision check %+v: %v", tc, err)
		}
	}
}
