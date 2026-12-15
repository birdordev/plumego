package localruntime

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveNativeLNMPParallelPHPVersions(t *testing.T) {
	alternate := os.Getenv("CMP_TEST_NATIVE_LNMP_ALTERNATE_PHP")
	if alternate == "" {
		t.Skip("requires a disposable root Linux systemd environment and a second PHP-FPM runtime")
	}
	root, err := os.MkdirTemp("", "lnmp-php-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	binary := func(path string) delivery.NativeLNMPBinary {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return delivery.NativeLNMPBinary{Path: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	initSite := func(name, siteUser, dbUser string, webPort, dbPort int) (delivery.NativeLNMPProfile, string) {
		t.Helper()
		directory := filepath.Join(root, name)
		private := filepath.Join(directory, "private")
		for _, dir := range []string{directory, private} {
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(private, 0700); err != nil {
			t.Fatal(err)
		}
		password := filepath.Join(directory, "app-password")
		admin := filepath.Join(private, "admin-password")
		for _, path := range []string{password, admin} {
			if err := os.WriteFile(path, []byte(rand.Text()), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := exec.CommandContext(ctx, "/usr/bin/chown", siteUser, password).Run(); err != nil {
			t.Fatal(err)
		}
		site := delivery.NativeLNMPProfile{Name: name, SiteUser: siteUser, MySQLUser: dbUser, Database: "db_" + strings.ReplaceAll(name, "-", "_"),
			DBUser: "app", MySQLData: filepath.Join(directory, "data"), Password: password, WebPort: webPort, MySQLPort: dbPort,
			Nginx: binary("/usr/sbin/nginx"), MySQL: binary("/usr/sbin/mysqld")}
		profile, bootstrap := filepath.Join(private, "bootstrap-site.json"), filepath.Join(private, "bootstrap.json")
		retirementFixtureJSON(t, profile, site)
		retirementFixtureJSON(t, bootstrap, delivery.NativeLNMPDatabaseBootstrap{Site: profile, Client: binary("/usr/bin/mysql"), AdminPassword: admin})
		if _, err := delivery.InitializeNativeLNMPDatabase(ctx, bootstrap); err != nil {
			t.Fatal(err)
		}
		cleanupNativeLNMPFixtureUnits(t, name)
		return site, private
	}
	makeBundle := func(site delivery.NativeLNMPProfile, private, version, php string, ini *delivery.NativeLNMPBinary) delivery.NativeLNMPReleaseBundle {
		t.Helper()
		directory := filepath.Dir(private)
		site.Version, site.PHP, site.PHPINI = version, binary(php), ini
		site.Config, site.Content = filepath.Join(directory, "config-"+version), filepath.Join(directory, "web-"+version)
		for _, dir := range []string{site.Config, site.Content} {
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
		}
		const probe = `<?php
$db = new mysqli(getenv("DB_HOST"), getenv("DB_USER"), file_get_contents(getenv("DB_PASSWORD_FILE")), getenv("DB_NAME"), (int)getenv("DB_PORT"));
echo PHP_MAJOR_VERSION . "." . PHP_MINOR_VERSION . " " . $db->query("SELECT DATABASE()")->fetch_row()[0];
`
		if err := os.WriteFile(filepath.Join(site.Content, "readyz.php"), []byte(probe), 0644); err != nil {
			t.Fatal(err)
		}
		profile, bundle := filepath.Join(private, version+".json"), filepath.Join(private, "bundle-"+version)
		retirementFixtureJSON(t, profile, site)
		if _, err := delivery.PrepareNativeLNMP(ctx, profile, bundle); err != nil {
			t.Fatal(err)
		}
		return delivery.NativeLNMPReleaseBundle{Profile: profile, Bundle: bundle, SHA256: binary(filepath.Join(bundle, "receipt.json")).SHA256}
	}
	apply := func(private string, candidate delivery.NativeLNMPReleaseBundle, current *delivery.NativeLNMPReleaseBundle) {
		t.Helper()
		profile := filepath.Join(private, "release.json")
		retirementFixtureJSON(t, profile, delivery.NativeLNMPReleaseProfile{Candidate: candidate, Current: current})
		plan, err := delivery.PlanNativeLNMPRelease(ctx, profile)
		if err != nil {
			t.Fatal(err)
		}
		result, err := delivery.ApplyNativeLNMPRelease(ctx, profile, plan.SHA256)
		if err != nil || result.State != "active" {
			t.Fatalf("apply verified PHP release: state=%s, error=%v", result.State, err)
		}
	}
	check := func(site delivery.NativeLNMPProfile, php string) {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/readyz", site.WebPort), nil)
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Timeout: 3 * time.Second}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 128))
		closeErr := response.Body.Close()
		if response.StatusCode != http.StatusOK || string(body) != php+" "+site.Database || readErr != nil || closeErr != nil {
			t.Fatalf("site %s PHP or database identity mismatch: status=%d, read=%v, close=%v", site.Name, response.StatusCode, readErr, closeErr)
		}
	}
	secondINI := filepath.Join(root, "php84.ini")
	if err := os.WriteFile(secondINI, []byte("display_errors=Off\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ini := binary(secondINI)
	first, firstPrivate := initSite("php-first", "www-data", "mysql", 18182, 13317)
	second, secondPrivate := initSite("php-second", "plm-www", "plm-mysql", 18183, 13318)
	baseline := makeBundle(first, firstPrivate, "v1", "/usr/sbin/php-fpm8.3", nil)
	upgrade := makeBundle(first, firstPrivate, "v2", alternate, &ini)
	sibling := makeBundle(second, secondPrivate, "v1", alternate, &ini)
	apply(firstPrivate, baseline, nil)
	apply(secondPrivate, sibling, nil)
	check(first, "8.3")
	check(second, "8.4")
	invocations := func() string {
		t.Helper()
		data, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--value", "--property=InvocationID",
			"plumego-lnmp-php-second-nginx.service", "plumego-lnmp-php-second-php.service", "plumego-lnmp-php-second-mysql.service").Output()
		if err != nil || len(strings.Fields(string(data))) != 3 {
			t.Fatalf("read independent site runtime generations: %v", err)
		}
		return string(data)
	}
	before := invocations()
	apply(firstPrivate, upgrade, &baseline)
	check(first, "8.4")
	check(second, "8.4")
	apply(firstPrivate, baseline, &upgrade)
	check(first, "8.3")
	check(second, "8.4")
	if invocations() != before {
		t.Fatal("upgrading or rolling back the first site restarted services of the second site")
	}
}
