//go:build linux || darwin

package delivery

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLivePostgresWALHealth(t *testing.T) {
	bin, cli := os.Getenv("PLUMEGO_POSTGRES_TEST_BIN"), os.Getenv("PLUMEGO_TEST_SITE_DELIVERY")
	if bin == "" || cli == "" {
		t.Skip("PostgreSQL binaries and a built site-delivery command are required")
	}
	root, err := os.MkdirTemp("/private/tmp", "plm-wal.")
	if os.IsNotExist(err) {
		root, err = os.MkdirTemp("/tmp", "plm-wal.")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	data, archive := filepath.Join(root, "data"), filepath.Join(root, "archive")
	if err := os.Mkdir(archive, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(name string, args ...string) string {
		t.Helper()
		result, err := exec.CommandContext(t.Context(), filepath.Join(bin, name), args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, result)
		}
		return strings.TrimSpace(string(result))
	}
	run("initdb", "-D", data, "--auth-local=peer", "--auth-host=reject", "--no-locale", "--encoding=UTF8", "--wal-segsize=1")
	run("pg_ctl", "-D", data, "-l", filepath.Join(root, "server.log"), "-w", "-o", "-c listen_addresses= -c unix_socket_directories="+root+" -c archive_mode=on", "start")
	t.Cleanup(func() {
		if out, err := exec.Command(filepath.Join(bin, "pg_ctl"), "-D", data, "-w", "-m", "immediate", "stop").CombinedOutput(); err != nil {
			t.Errorf("stop PostgreSQL: %v\n%s", err, out)
		}
	})
	psql := filepath.Join(bin, "psql")
	query := func(sql string) string {
		return run("psql", "-XwAtq", "-v", "ON_ERROR_STOP=1", "-h", root, "-p", "5432", "-d", "postgres", "-c", sql)
	}
	profile := filepath.Join(root, "archive.json")
	control := filepath.Join(root, "pg_controldata")
	if err := os.Symlink(filepath.Join(bin, "pg_controldata"), control); err != nil {
		t.Fatal(err)
	}
	config := PostgresArchiveProfile{
		DataDirectory: data, Archive: archive, ControlData: control,
		SystemID: query("SELECT system_identifier FROM pg_control_system()"),
	}
	fixtureJSON(t, profile, config)
	waitState := func(want string, maxBacklog time.Duration) PostgresWALHealth {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for {
			health, err := ReadPostgresWALHealth(t.Context(), profile, psql, root, 5432, maxBacklog)
			if err != nil {
				t.Fatalf("waiting for %s: %v", want, err)
			}
			if health.State == want {
				return health
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %s, last observation %+v", want, health)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	setArchiveCommand := func(command string) {
		query("ALTER SYSTEM SET archive_command = '" + strings.ReplaceAll(command, "'", "''") + "'")
		query("SELECT pg_reload_conf()")
	}
	waitState("disabled", time.Second)
	setArchiveCommand("/bin/sleep 3; exit 1")
	waitState("awaiting_archive", time.Second)
	query("CREATE TABLE wal_health_check (n integer); INSERT INTO wal_health_check VALUES (1); SELECT pg_switch_wal()")
	if got := waitState("lagging", time.Nanosecond); got.PendingFiles < 1 || got.OldestPending == nil {
		t.Fatalf("pending segment not found: %+v", got)
	}
	if got := waitState("failed", time.Second); got.LastFailedAt == nil {
		t.Fatalf("archive failure was not recorded: %+v", got)
	}
	setArchiveCommand(fmt.Sprintf("%q postgres-wal-archive -postgres-wal-profile %q -wal-file %%f", cli, profile))
	if got := waitState("healthy", time.Second); got.PendingFiles != 0 || got.LastArchivedAt == nil || got.LastFailedAt == nil {
		t.Fatalf("archive did not recover: %+v", got)
	}
	lastFile := query("SELECT last_archived_wal FROM pg_stat_archiver")
	segment := filepath.Join(archive, lastFile)
	held := filepath.Join(root, "held-wal")
	if err := os.Rename(segment, held); err != nil {
		t.Fatal(err)
	}
	waitState("archive_unverified", time.Second)
	if err := os.Symlink(held, segment); err != nil {
		t.Fatal(err)
	}
	waitState("archive_unverified", time.Second)
	if err := os.Remove(segment); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(held, segment); err != nil {
		t.Fatal(err)
	}
	waitState("healthy", time.Second)
	out, err := exec.CommandContext(t.Context(), cli, "postgres-wal-health", "-postgres-wal-profile",
		profile, "-postgres-wal-psql", psql, "-postgres-wal-socket", root).Output()
	if err != nil {
		t.Fatal(err)
	}
	var health PostgresWALHealth
	if err := json.Unmarshal(out, &health); err != nil || health.State != "healthy" || strings.Contains(string(out), data) {
		t.Fatalf("unexpected CLI response: %s (%v)", out, err)
	}
	config.SystemID = "1"
	fixtureJSON(t, profile, config)
	if _, err := ReadPostgresWALHealth(t.Context(), profile, psql, root, 5432, time.Second); err == nil {
		t.Fatal("accepted a different cluster identity")
	}
}
