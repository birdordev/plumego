//go:build linux

package delivery

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 仅在隔离的恢复副本内执行，不修改封存目录或外部账号。
type recoveryCredentials struct {
	path     string
	initial  string
	admin    func(string)
	uid, gid int
}

func prepareRecoveryCredentials(t *testing.T, ctx context.Context, base, dir string, uid, gid int) recoveryCredentials {
	t.Helper()
	socket := "--socket=" + dir + "/socket/mysql.sock"
	adminPath := filepath.Join(base, "admin.cnf")
	admin, initial := rand.Text(), rand.Text()
	if err := writeLNMPClientOptions(adminPath, "root", admin); err != nil {
		t.Fatal(err)
	}
	db := func(options, statement string) {
		t.Helper()
		cmd := lnmpCommand(ctx, "/usr/bin/mysql", options, "--protocol=SOCKET", socket, "--user=root", "--batch", "--skip-column-names")
		cmd.Stdin = strings.NewReader(statement + "; SELECT @@global.super_read_only;")
		// 不转发客户端诊断、SQL 或口令。
		out, err := cmd.Output()
		if err != nil || strings.TrimSpace(string(out)) != "1" {
			t.Fatal("isolated database credential transition failed")
		}
	}

	db("--no-defaults", "ALTER USER 'root'@'localhost' IDENTIFIED BY '"+admin+"'; CREATE USER 'reader'@'localhost' IDENTIFIED BY '"+initial+"'; GRANT SELECT ON fixture.proof TO 'reader'@'localhost'; SET GLOBAL super_read_only=ON")
	c := recoveryCredentials{path: filepath.Join(base, "application.password"), uid: uid, gid: gid, initial: initial,
		admin: func(statement string) {
			db("--defaults-file="+adminPath, "SET GLOBAL super_read_only=OFF; "+statement+"; SET GLOBAL super_read_only=ON")
		}}
	c.publish(t, initial)
	return c
}

func (c recoveryCredentials) publish(t *testing.T, password string) {
	t.Helper()
	next := c.path + ".next"
	if err := writeBundleFile(next, []byte(password+"\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(next, c.uid, c.gid); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, c.path); err != nil {
		t.Fatal(err)
	}
	if err := syncDeliveryDirectory(filepath.Dir(c.path)); err != nil {
		t.Fatal(err)
	}
	saved, err := readLNMPPassword(c.path)
	if err != nil || subtle.ConstantTimeCompare([]byte(saved), []byte(password)) != 1 {
		t.Fatal("application credential readback failed")
	}
}

func (c recoveryCredentials) rotate(t *testing.T, probe func(bool)) {
	t.Helper()
	candidate := rand.Text()
	c.admin("ALTER USER 'reader'@'localhost' IDENTIFIED BY '" + candidate + "' RETAIN CURRENT PASSWORD")
	probe(true)
	// 模拟发布与数据库不匹配的代次，恢复原文件后仍能读回业务数据。
	c.publish(t, rand.Text())
	probe(false)
	c.publish(t, c.initial)
	probe(true)
	c.publish(t, candidate)
	probe(true)
	c.admin("ALTER USER 'reader'@'localhost' DISCARD OLD PASSWORD")
	probe(true)
	c.publish(t, c.initial)
	probe(false)
	c.publish(t, candidate)
	probe(true)
	t.Log("verified credential overlap, rollback, and retirement through fresh HTTP requests")
}

func TestNativeLNMPClientOptionCollision(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "options.cnf")
	if err := writeLNMPClientOptions(path, "reader", rand.Text()); err != nil {
		t.Fatal(err)
	}
	original, err := readPrivate(path, 1024)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.cnf")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, link} {
		if err := writeLNMPClientOptions(name, "root", rand.Text()); !errors.Is(err, os.ErrExist) {
			t.Fatalf("expected existing destination: %v", err)
		}
		current, err := readPrivate(path, 1024)
		if err != nil || subtle.ConstantTimeCompare(current, original) != 1 {
			t.Fatal("existing options changed")
		}
	}
}
