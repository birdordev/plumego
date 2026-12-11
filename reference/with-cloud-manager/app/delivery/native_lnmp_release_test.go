package delivery

import "testing"

func TestNativeLNMPReleaseGuardsDatabaseAndServiceIdentity(t *testing.T) {
	current := NativeLNMPProfile{Name: "fixture", Version: "v1", Config: "/srv/site/v1", Content: "/srv/site/current", MySQLData: "/srv/mysql",
		WebPort: 8080, MySQLPort: 3308, MySQL: NativeLNMPBinary{Path: "/usr/sbin/mysqld"}, PHP: NativeLNMPBinary{Path: "/opt/php1/php-fpm"}}
	candidate := current
	candidate.Config, candidate.Content, candidate.Version = "/srv/site/v2", "/srv/site/candidate", "v2"
	candidate.PHP, candidate.PHPINI = NativeLNMPBinary{Path: "/opt/php2/php-fpm"}, &NativeLNMPBinary{Path: "/opt/php2/php.ini"}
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
