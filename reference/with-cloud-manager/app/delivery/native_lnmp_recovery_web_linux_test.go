//go:build linux

package delivery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const restoredPHPProbe = `<?php
try {
    $password = rtrim(file_get_contents(getenv("DB_PASSWORD_FILE")), "\n");
    $db = new PDO("mysql:unix_socket=" . getenv("RECOVERY_SOCKET") . ";dbname=" . getenv("DB_NAME"), getenv("DB_USER"), $password);
    $value = $db->query("SELECT HEX(payload) FROM proof WHERE id=7")->fetchColumn();
    $page = file_get_contents(__DIR__ . "/index.html");
    if ($value !== "0011FF" || $page !== "protected website release\n") {
        http_response_code(503);
        echo "sample mismatch";
        exit;
    }
    echo $page, $value;
} catch (Throwable $error) {
    http_response_code(503);
    echo "database unavailable";
}
`

// 恢复和复核均由同一个非特权身份完成，服务只使用独立的运行副本。
func TestLNMPRecoveryCopy(t *testing.T) {
	mode := os.Getenv("CMP_TEST_LNMP_COPY")
	if mode == "" {
		t.Skip("requires the isolated web drill")
	}
	if os.Geteuid() == 0 {
		t.Fatal("recovery must run unprivileged")
	}
	ctx := t.Context()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	profileFile := filepath.Join(dir, "profile.json")
	const operation = "web-drill"
	if mode == "verify" {
		var saved SiteRecoveryDrillReport
		if err := DecodeFile(filepath.Join(dir, "saved.json"), &saved); err != nil {
			t.Fatal(err)
		}
		report, err := VerifySiteRecoveryDrill(ctx, profileFile, operation, saved.PlanSHA256)
		if err != nil || report != saved {
			t.Fatalf("sealed result changed: %v", err)
		}
		return
	}
	if mode != "prepare" {
		t.Fatal("invalid drill mode")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 || filepath.Base(dir) != "work" || !strings.HasPrefix(dir, "/tmp/lnmp-") {
		t.Fatalf("need a fresh private recovery directory: %v", err)
	}
	p, _ := prepareNativeDrill(t, ctx, dir, true)
	writeNativeDrillFixture(t, profileFile, p)
	plan, err := PlanSiteRecoveryDrill(ctx, profileFile)
	if err != nil {
		t.Fatal(err)
	}
	report, wrote, err := ExecuteSiteRecoveryDrill(ctx, profileFile, operation, plan, true, func(ctx context.Context) error { return ctx.Err() })
	if err != nil || !wrote || !report.ObjectivesMet {
		t.Fatalf("restore failed: %v", err)
	}
	writeNativeDrillFixture(t, filepath.Join(dir, "saved.json"), report)
	for _, name := range []string{"data", "website"} {
		if err := os.CopyFS(name, os.DirFS(filepath.Join(p.Destination, name))); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"socket", "baseline", "broken", "nginx", "php"} {
		if err := os.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := mysqlPITRConfig("my.cnf", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("baseline/readyz.php", []byte("<?php echo 'maintenance';"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS("broken", os.DirFS("website")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("broken/index.html", []byte("different release"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLiveRestoredLNMP(t *testing.T) {
	if os.Getenv("CMP_TEST_LNMP_WEB") != "1" {
		t.Skip("requires dedicated Linux fixture")
	}
	if os.Geteuid() != 0 {
		t.Fatal("controller requires root-owned configuration")
	}
	account, err := user.Lookup("drill")
	if err != nil {
		t.Fatal(err)
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil || uid == 0 {
		t.Fatal("invalid drill uid")
	}
	gid, err := strconv.ParseUint(account.Gid, 10, 32)
	if err != nil || gid == 0 {
		t.Fatal("invalid drill gid")
	}
	base, err := os.MkdirTemp("/tmp", "lnmp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(base); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(base, 0711); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "work")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(dir, int(uid), int(gid)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Minute)
	t.Cleanup(cancel)
	command := func(bin string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=/usr/sbin:/usr/bin:/bin", "LANG=C", "TZ=UTC"}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
		return cmd
	}
	copyStep := func(mode string) {
		t.Helper()
		cmd := command(os.Args[0], "-test.run=^TestLNMPRecoveryCopy$", "-test.timeout=2m")
		cmd.Env = append(cmd.Env, "CMP_TEST_LNMP_COPY="+mode)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("copy %s: %v %s", mode, err, out)
		}
	}
	copyStep("prepare")
	mysqld := command("/usr/sbin/mysqld", "--defaults-file="+filepath.Join(dir, "my.cnf"))
	exited := startRecoveryService(t, mysqld, syscall.SIGTERM)
	mysql := isolatedMySQL{client: "/usr/bin/mysql"}
	if err := mysql.wait(ctx, dir, exited); err != nil {
		t.Fatal(err)
	}
	credentials := prepareRecoveryCredentials(t, ctx, base, dir, int(uid), int(gid))
	runRecoveryWeb(t, ctx, base, dir, command, credentials)
	copyStep("verify")
}

func startRecoveryService(t *testing.T, cmd *exec.Cmd, signal syscall.Signal) chan error {
	t.Helper()
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		err := cmd.Process.Signal(signal)
		select {
		case status := <-done:
			if err != nil || status != nil {
				t.Errorf("stop %s: %v", cmd.Path, errors.Join(err, status))
			}
		case <-time.After(15 * time.Second):
			t.Errorf("timeout stopping %s: %v", cmd.Path, errors.Join(err, cmd.Process.Kill(), <-done))
		}
	})
	return done
}

func runRecoveryWeb(t *testing.T, ctx context.Context, base, dir string, command func(string, ...string) *exec.Cmd, credentials recoveryCredentials) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	root, err := openLNMPConfigRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	release := func(version string) nativeLNMPRelease {
		site := NativeLNMPProfile{Name: "fixture", Version: version, NginxReload: true, SiteUser: "drill", WebPort: port, Content: filepath.Join(dir, version), Config: base, Database: "fixture", DBUser: "reader", Password: credentials.path}
		files := site.render()
		replace := strings.NewReplacer("/run/plumego-lnmp-fixture-nginx", dir+"/nginx", "/run/plumego-lnmp-fixture-php", dir+"/php")
		nginx := replace.Replace(files["nginx.conf"])
		php := replace.Replace(files["php-fpm.conf"]) + "env[RECOVERY_SOCKET] = " + dir + "/socket/mysql.sock\n"
		return nativeLNMPRelease{site: site, units: []string{"fixture-mysql.service", "fixture-php.service", "fixture-nginx.service"},
			files: map[string]string{"nginx.conf": nginx, "fixture-nginx.sha256": sum([]byte(nginx)), "php-fpm.conf": php}}
	}
	first, broken, next := release("baseline"), release("broken"), release("website")
	if err := first.installConfig(); err != nil {
		t.Fatal(err)
	}
	startRecoveryService(t, command("/usr/sbin/php-fpm8.3", "-F", "-y", base+"/php-fpm.conf"), syscall.SIGQUIT)
	nginx := command("/usr/sbin/nginx", "-e", "stderr", "-p", dir, "-c", base+"/nginx.conf", "-g", "daemon off;")
	startRecoveryService(t, nginx, syscall.SIGQUIT)
	if err := first.awaitNginxRevision(ctx); err != nil {
		t.Fatal(err)
	}
	pid := fmt.Sprint(nginx.Process.Pid)
	signals := 0
	control := lnmpNginxControl{
		invocations: func(context.Context, []string) (string, error) { return pid, nginx.Process.Signal(syscall.Signal(0)) },
		signal: func(context.Context, string) error {
			signals++
			return nginx.Process.Signal(syscall.SIGHUP)
		},
	}
	check := func(r nativeLNMPRelease, status int, want string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, nativeLNMPHealthURL(port), nil)
		if err != nil {
			t.Fatal(err)
		}
		client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 1024))
		revisions := res.Header.Values(lnmpNginxRevisionHeader)
		if err := errors.Join(err, res.Body.Close()); err != nil || res.StatusCode != status || len(revisions) != 1 || revisions[0] != r.site.nginxRevision() || string(body) != want {
			t.Fatalf("unexpected response for %s: status=%d error=%v", r.site.Version, res.StatusCode, err)
		}
	}
	// 回退信号发出前，确认已加载的故障版本确实因样本不一致返回 503。
	signal := control.signal
	control.signal = func(ctx context.Context, unit string) error {
		if signals == 1 {
			check(broken, http.StatusServiceUnavailable, "sample mismatch")
		}
		return signal(ctx, unit)
	}
	check(first, http.StatusOK, "maintenance")
	if state, err := control.switchRelease(ctx, root, broken, first, pid); state != "rolled_back" || err == nil || signals != 2 {
		t.Fatalf("expected rollback: state=%s signals=%d err=%v", state, signals, err)
	}
	check(first, http.StatusOK, "maintenance")
	if state, err := control.switchRelease(ctx, root, next, first, pid); state != "active" || err != nil || signals != 3 {
		t.Fatalf("expected recovered release: state=%s signals=%d err=%v", state, signals, err)
	}
	check(next, http.StatusOK, nativeDrillFileSample+"0011FF")
	if state, err := control.switchRelease(ctx, root, next, first, pid); state != "active" || err != nil || signals != 3 {
		t.Fatalf("reconciliation reloaded the site: state=%s signals=%d err=%v", state, signals, err)
	}
	check(next, http.StatusOK, nativeDrillFileSample+"0011FF")
	credentials.rotate(t, func(healthy bool) {
		if healthy {
			check(next, http.StatusOK, nativeDrillFileSample+"0011FF")
		} else {
			check(next, http.StatusServiceUnavailable, "database unavailable")
		}
	})
	if signals != 3 {
		t.Fatal("credential handover unexpectedly reloaded Nginx")
	}
	t.Log("verified maintenance rollback and recovered HTTP file/MySQL sample on the same Nginx master")
}
