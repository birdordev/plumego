package delivery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const mysqlReplayUser = "plumego_replay"

type isolatedMySQL struct {
	server string
	client string
}

func mysqlPITRConfig(path, location string) error {
	settings := fmt.Sprintf(`[mysqld]
datadir=%s/data
socket=%s/socket/mysql.sock
pid-file=%s/socket/mysql.pid
skip-networking
mysqlx=OFF
skip-log-bin
local-infile=OFF
secure-file-priv=NULL
event-scheduler=OFF
`, location, location, location)
	return os.WriteFile(path, []byte(settings), 0600)
}

func (m isolatedMySQL) command(ctx context.Context, dir, user string, args ...string) *exec.Cmd {
	flags := []string{"--no-defaults", "--protocol=SOCKET", "--socket=" + filepath.Join(dir, "socket", "mysql.sock"),
		"--connect-timeout=3", "--user=" + user, "--skip-password", "--binary-mode", "--local-infile=OFF"}
	cmd := exec.CommandContext(ctx, m.client, append(flags, args...)...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "TZ=UTC",
		"MYSQL_TEST_LOGIN_FILE=" + filepath.Join(dir, "unused.mylogin.cnf")}
	return cmd
}

func (m isolatedMySQL) admin(ctx context.Context, dir, query string) (string, error) {
	cmd := m.command(ctx, dir, "root", "--batch", "--skip-column-names", "--execute", query)
	output, err := cmd.Output()
	if err != nil || len(output) > 1024 {
		return "", errors.Join(errMySQLPITR, err)
	}
	return strings.TrimSpace(string(output)), nil
}

func (p MySQLPITRApprovalProfile) replayMySQL(ctx context.Context, dir string, sql io.Reader) (time.Time, error) {
	instance := isolatedMySQL{server: p.MySQLD, client: p.MySQL}
	return instance.run(ctx, dir, func() (time.Time, error) { return p.restoreMySQLRows(ctx, instance, dir, sql) })
}

func (m isolatedMySQL) run(ctx context.Context, dir string, restore func() (time.Time, error)) (readBack time.Time, retErr error) {
	config := filepath.Join(dir, "my.cnf")
	if len(filepath.Join(dir, "socket", "mysql.sock")) > 103 {
		return readBack, errMySQLPITR
	}
	for _, name := range [...]string{"socket", "data"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			return readBack, err
		}
	}
	if err := mysqlPITRConfig(config, dir); err != nil {
		return readBack, err
	}
	init := exec.CommandContext(ctx, m.server, "--defaults-file="+config, "--initialize-insecure")
	init.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "TZ=UTC", "UMASK=0600", "UMASK_DIR=0700",
		"HOME=" + dir, "TMPDIR=" + dir}
	if err := init.Run(); err != nil {
		return readBack, errors.Join(errMySQLPITR, err)
	}
	server := exec.CommandContext(ctx, m.server, "--defaults-file="+config)
	server.Env = init.Env
	server.Cancel = func() error { return server.Process.Signal(syscall.SIGTERM) }
	server.WaitDelay = 15 * time.Second
	if err := server.Start(); err != nil {
		return readBack, errors.Join(errMySQLPITR, err)
	}
	exited := make(chan error, 1)
	go func() { exited <- server.Wait() }()
	defer func() {
		err := server.Process.Signal(syscall.SIGTERM)
		wait := time.NewTimer(15 * time.Second)
		defer wait.Stop()
		select {
		case status := <-exited:
			if status != nil || err != nil && !errors.Is(err, os.ErrProcessDone) {
				retErr = errors.Join(retErr, errMySQLPITR)
			}
		case <-wait.C:
			killErr := server.Process.Kill()
			if errors.Is(killErr, os.ErrProcessDone) {
				killErr = nil
			}
			retErr = errors.Join(retErr, errMySQLPITR, killErr, <-exited)
		}
	}()
	if err := m.wait(ctx, dir, exited); err != nil {
		return readBack, err
	}
	return restore()
}

func (m isolatedMySQL) isolation(ctx context.Context, dir string) (string, error) {
	return m.admin(ctx, dir, `SELECT @@global.skip_networking AND NOT @@global.log_bin AND NOT @@global.local_infile
		AND UPPER(COALESCE(@@global.secure_file_priv, 'NULL'))='NULL' AND @@global.event_scheduler='OFF'
		AND NOT EXISTS(SELECT 1 FROM information_schema.plugins WHERE plugin_name='mysqlx' AND plugin_status='ACTIVE');`)
}

func (m isolatedMySQL) wait(ctx context.Context, dir string, exited chan error) error {
	ready, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		call, stop := context.WithTimeout(ready, 4*time.Second)
		state, err := m.isolation(call, dir)
		stop()
		if err == nil {
			if state != "1" {
				return errMySQLPITR
			}
			return nil
		}
		select {
		case status := <-exited:
			exited <- status
			return errMySQLPITR
		case <-ready.Done():
			return ready.Err()
		case <-tick.C:
		}
	}
}

func (p MySQLPITRApprovalProfile) restoreMySQLRows(ctx context.Context, instance isolatedMySQL, dir string, sql io.Reader) (time.Time, error) {
	setup := fmt.Sprintf("CREATE DATABASE `%s`; CREATE USER '%s'@'localhost'; "+
		"GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'localhost'; "+
		"GRANT BINLOG_ADMIN, SESSION_VARIABLES_ADMIN ON *.* TO '%s'@'localhost';",
		p.Database, mysqlReplayUser, p.Database, mysqlReplayUser, mysqlReplayUser)
	if _, err := instance.admin(ctx, dir, setup); err != nil {
		return time.Time{}, err
	}
	cmd := instance.command(ctx, dir, mysqlReplayUser, "--database="+p.Database)
	cmd.Stdin = sql
	if err := cmd.Run(); err != nil {
		return time.Time{}, errMySQLPITR
	}
	w := p.Witness
	query := fmt.Sprintf("START TRANSACTION READ ONLY; SELECT (SELECT COUNT(*) FROM `%[1]s`.`%[2]s` WHERE `%[3]s`=%[4]d)=1 "+
		"AND NOT EXISTS(SELECT 1 FROM `%[1]s`.`%[2]s` WHERE `%[3]s`=%[5]d) "+
		"AND (SELECT SHA2(CONVERT(`%[6]s` USING utf8mb4),256) FROM `%[1]s`.`%[2]s` WHERE `%[3]s`=%[4]d LIMIT 1)='%[7]s'; COMMIT;",
		p.Database, w.Table, w.KeyColumn, *w.BeforeKey, *w.AfterKey, w.Column, w.SHA256)
	value, err := instance.admin(ctx, dir, query)
	if err != nil || value != "1" {
		return time.Time{}, errMySQLPITR
	}
	readBack := time.Now().UTC()
	if _, err := instance.admin(ctx, dir, "DROP USER '"+mysqlReplayUser+"'@'localhost';"); err != nil {
		return time.Time{}, err
	}
	return readBack, nil
}
