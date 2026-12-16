package delivery

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

var errLNMPDatabase = errors.New("cannot initialize the new native LNMP database")

type NativeLNMPDatabaseBootstrap struct {
	Site          string           `json:"site_profile"`
	Client        NativeLNMPBinary `json:"mysql_client"`
	AdminPassword string           `json:"admin_password_file"`
}

type NativeLNMPDatabaseReceipt struct {
	Site     string `json:"site"`
	Database string `json:"database"`
	User     string `json:"user"`
	Data     string `json:"data_directory"`
	MySQLSHA string `json:"mysql_sha256"`
}

func InitializeNativeLNMPDatabase(ctx context.Context, bootstrap string) (NativeLNMPDatabaseReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	input, err := loadNativeLNMPDatabase(ctx, bootstrap)
	if err != nil {
		return NativeLNMPDatabaseReceipt{}, err
	}
	return input.initializeDatabase(ctx, nil, nil)
}

type nativeLNMPDatabase struct {
	site                       NativeLNMPProfile
	bootstrap                  NativeLNMPDatabaseBootstrap
	uid, gid                   int
	appPassword, adminPassword string
	credentialGeneration       string
}

func loadNativeLNMPDatabase(ctx context.Context, bootstrap string) (nativeLNMPDatabase, error) {
	d, err := describeNativeLNMPDatabase(bootstrap)
	if err != nil {
		return nativeLNMPDatabase{}, err
	}
	if err := checkProjectArtifact(ctx, d.site.MySQL.Path, d.site.MySQL.SHA256, true); err != nil {
		return nativeLNMPDatabase{}, errors.Join(errLNMPDatabase, err)
	}
	if err := checkProjectArtifact(ctx, d.bootstrap.Client.Path, d.bootstrap.Client.SHA256, true); err != nil {
		return nativeLNMPDatabase{}, errors.Join(errLNMPDatabase, err)
	}
	appPassword, err := readLNMPPassword(d.site.Password)
	adminPassword, adminErr := readLNMPPassword(d.bootstrap.AdminPassword)
	if err != nil || adminErr != nil || subtle.ConstantTimeCompare([]byte(appPassword), []byte(adminPassword)) == 1 {
		return nativeLNMPDatabase{}, errors.Join(errLNMPDatabase, err, adminErr)
	}
	after, err := d.passwordFileGeneration()
	if err != nil || after != d.credentialGeneration {
		return nativeLNMPDatabase{}, errors.Join(errLNMPDatabase, err)
	}
	d.appPassword, d.adminPassword = appPassword, adminPassword
	return d, nil
}

func describeNativeLNMPDatabase(bootstrap string) (nativeLNMPDatabase, error) {
	var input NativeLNMPDatabaseBootstrap
	var site NativeLNMPProfile
	if err := DecodeFile(bootstrap, &input); err != nil {
		return nativeLNMPDatabase{}, err
	}
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return nativeLNMPDatabase{}, errLNMPDatabase
	}
	if err := DecodeFile(input.Site, &site); err != nil {
		return nativeLNMPDatabase{}, fmt.Errorf("%w: cannot decode site profile", errLNMPDatabase)
	}
	if !validNativeLNMPDatabaseSite(site) || input.AdminPassword == site.Password ||
		!validUnitPath(input.Client.Path) || !validUnitPath(input.AdminPassword) ||
		!hexDigestPattern.MatchString(site.MySQL.SHA256) || !hexDigestPattern.MatchString(input.Client.SHA256) ||
		!disjointSnapshotLocations(input.AdminPassword, site.MySQLData) {
		return nativeLNMPDatabase{}, errLNMPDatabase
	}
	account, err := user.Lookup(site.MySQLUser)
	if err != nil {
		return nativeLNMPDatabase{}, errLNMPDatabase
	}
	uid, uidErr := strconv.Atoi(account.Uid)
	gid, gidErr := strconv.Atoi(account.Gid)
	if uidErr != nil || gidErr != nil || uid <= 0 || gid < 0 {
		return nativeLNMPDatabase{}, errLNMPDatabase
	}
	d := nativeLNMPDatabase{site: site, bootstrap: input, uid: uid, gid: gid}
	generation, err := d.passwordFileGeneration()
	if err != nil {
		return nativeLNMPDatabase{}, err
	}
	d.credentialGeneration = generation
	return d, nil
}

func validNativeLNMPDatabaseSite(p NativeLNMPProfile) bool {
	if !namePattern.MatchString(p.Name) || !nativeUser.MatchString(p.MySQLUser) || p.MySQLUser == "root" || p.MySQLUser == "nobody" ||
		!sqlNamePattern.MatchString(p.DBUser) || p.DBUser == "root" || !sqlNamePattern.MatchString(p.Database) ||
		!validUnitPath(p.MySQL.Path) || !validUnitPath(p.Password) || !validUnitPath(p.MySQLData) ||
		!disjointSnapshotLocations(p.Password, p.MySQLData) {
		return false
	}
	switch strings.ToLower(p.Database) {
	case "mysql", "sys", "information_schema", "performance_schema":
		return false
	}
	parent := filepath.Dir(p.MySQLData)
	resolved, err := filepath.EvalSymlinks(parent)
	return err == nil && resolved == parent && namePattern.MatchString(filepath.Base(p.MySQLData))
}

func readLNMPPassword(path string) (string, error) {
	raw, err := readPrivate(path, 1024)
	if err != nil {
		return "", errors.Join(errLNMPDatabase, err)
	}
	value := strings.TrimSuffix(string(raw), "\n")
	if len(value) < 16 || len(value) > 255 || !utf8.ValidString(value) ||
		strings.IndexFunc(value, unicode.IsControl) != -1 {
		return "", errLNMPDatabase
	}
	return value, nil
}

func (d nativeLNMPDatabase) initializeDatabase(ctx context.Context, beforeCreate func(*os.File) error,
	beforePublish func(*os.File, string) error,
) (_ NativeLNMPDatabaseReceipt, resultErr error) {
	p := d.site
	parentPath := filepath.Dir(p.MySQLData)
	parent, err := os.Open(parentPath)
	if err != nil {
		return NativeLNMPDatabaseReceipt{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, parent.Close()) }()
	if err := waitForDeliveryLock(ctx, parent); err != nil {
		return NativeLNMPDatabaseReceipt{}, err
	}
	if err := checkLNMPNewTarget(parent, p.MySQLData); err != nil {
		return NativeLNMPDatabaseReceipt{}, err
	}
	if beforeCreate != nil {
		if err := beforeCreate(parent); err != nil {
			return NativeLNMPDatabaseReceipt{}, err
		}
	}
	stage, err := os.MkdirTemp(filepath.Dir(p.MySQLData), ".lnmp-")
	if err != nil {
		return NativeLNMPDatabaseReceipt{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(stage)) }()
	data := filepath.Join(stage, "data")
	if err := os.Mkdir(data, 0700); err != nil {
		return NativeLNMPDatabaseReceipt{}, err
	}
	if err := errors.Join(os.Chown(stage, d.uid, d.gid), os.Chown(data, d.uid, d.gid)); err != nil {
		return NativeLNMPDatabaseReceipt{}, err
	}
	identity, err := os.Lstat(data)
	if err != nil {
		return NativeLNMPDatabaseReceipt{}, err
	}
	server := []string{"--no-defaults", "--user=" + p.MySQLUser, "--datadir=" + data, "--mysqlx=OFF", "--skip-log-bin"}
	init := lnmpCommand(ctx, p.MySQL.Path, append(server, "--initialize-insecure")...)
	if err := init.Run(); err != nil {
		return NativeLNMPDatabaseReceipt{}, fmt.Errorf("%w: initialize data directory: %w", errLNMPDatabase, errors.Join(err, ctx.Err()))
	}
	if err := p.bootstrapDatabase(ctx, stage, d.bootstrap.Client.Path, server, d.uid, d.gid, d.appPassword, d.adminPassword); err != nil {
		return NativeLNMPDatabaseReceipt{}, err
	}
	if err := os.Chown(stage, 0, 0); err != nil {
		return NativeLNMPDatabaseReceipt{}, err
	}
	current, err := os.Lstat(data)
	if err != nil || lnmpDirectoryIdentity(current, d.uid) == "" || !os.SameFile(identity, current) {
		return NativeLNMPDatabaseReceipt{}, errors.Join(errLNMPDatabase, err)
	}
	receipt := NativeLNMPDatabaseReceipt{Site: p.Name, Database: p.Database, User: p.DBUser, Data: p.MySQLData, MySQLSHA: p.MySQL.SHA256}
	doc, err := json.Marshal(receipt)
	if err != nil {
		return receipt, err
	}
	if err := writeBundleFile(filepath.Join(data, ".plumego-native-lnmp.json"), doc); err != nil {
		return receipt, err
	}
	if beforePublish != nil {
		if err := beforePublish(parent, data); err != nil {
			return receipt, err
		}
	}
	if err := errors.Join(checkLNMPNewTarget(parent, p.MySQLData), ctx.Err(), syncDeliveryDirectory(data)); err != nil {
		return receipt, err
	}
	if err := publishNativeLNMPDatabase(parent, stage, p.MySQLData); err != nil {
		return receipt, err
	}
	return receipt, parent.Sync()
}

func publishNativeLNMPDatabase(parent *os.File, stage, destination string) (retErr error) {
	target, err := os.OpenRoot(parent.Name())
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, target.Close()) }()
	current, err := target.Stat(".")
	before, beforeErr := parent.Stat()
	if err != nil || beforeErr != nil || !os.SameFile(current, before) {
		return errors.Join(errLNMPDatabase, err, beforeErr)
	}
	source, err := target.OpenRoot(filepath.Base(stage))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, source.Close()) }()
	_, err = renameWorkspaceDirectory(source, "data", target, filepath.Base(destination))
	return err
}

func checkLNMPNewTarget(parent *os.File, path string) error {
	before, err := parent.Stat()
	current, currentErr := os.Lstat(parent.Name())
	if err != nil || currentErr != nil || !current.IsDir() || current.Mode().Perm()&0022 != 0 ||
		!os.SameFile(before, current) || !lnmpRootOwned(before) {
		return errLNMPDatabase
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return errLNMPDatabase
	}
	return nil
}

func (p NativeLNMPProfile) bootstrapDatabase(ctx context.Context, stage, client string, server []string, uid, gid int,
	appPassword, adminPassword string,
) (retErr error) {
	socket := filepath.Join(stage, "mysql.sock")
	if len(socket) > 100 {
		return errLNMPDatabase
	}
	database := "`" + p.Database + "`"
	app := "'" + p.DBUser + "'"
	quote := func(secret string) string { return "'" + strings.ReplaceAll(secret, "'", "''") + "'" }
	setup := fmt.Sprintf("SET SESSION sql_mode='NO_BACKSLASH_ESCAPES';\nCREATE DATABASE %s;\n"+
		"ALTER USER 'root'@'localhost' IDENTIFIED BY %s;\n"+
		"CREATE USER %s@'127.0.0.1' IDENTIFIED BY %s;\nGRANT ALL ON %s.* TO %s@'127.0.0.1';\n"+
		"CREATE USER %s@'localhost' IDENTIFIED BY %s;\nGRANT ALL ON %s.* TO %s@'localhost';\n",
		database, quote(adminPassword), app, quote(appPassword), database, app, app, quote(appPassword), database, app)
	// 初始化脚本和客户端配置独立于 MySQL 可写的数据目录。只允许服务组穿过目录读取脚本。
	private, err := os.MkdirTemp("/run", ".lnmp-bootstrap-")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(private)) }()
	if err := os.Chown(private, 0, gid); err != nil {
		return err
	}
	if err := os.Chmod(private, 0710); err != nil {
		return err
	}
	initFile := filepath.Join(private, "setup.sql")
	if err := writeBundleFile(initFile, []byte(setup)); err != nil {
		return err
	}
	if err := os.Chmod(initFile, 0400); err != nil {
		return err
	}
	if err := os.Chown(initFile, uid, gid); err != nil {
		return err
	}
	appOptions, adminOptions := filepath.Join(private, "probe-app.cnf"), filepath.Join(private, "probe-admin.cnf")
	if err := errors.Join(writeLNMPClientOptions(appOptions, p.DBUser, appPassword),
		writeLNMPClientOptions(adminOptions, "root", adminPassword)); err != nil {
		return err
	}
	cmd := lnmpCommand(ctx, p.MySQL.Path, append(server, "--skip-networking", "--secure-file-priv=NULL", "--local-infile=OFF", "--socket="+socket,
		"--pid-file="+filepath.Join(stage, "mysql.pid"), "--init-file="+initFile)...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%w: start temporary MySQL: %w", errLNMPDatabase, errors.Join(err, ctx.Err()))
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), <-done)
		case err := <-done:
			return errors.Join(fmt.Errorf("%w: temporary MySQL exited before credential verification", errLNMPDatabase), err, ctx.Err())
		case <-ticker.C:
			if !p.probeDatabase(ctx, client, appOptions, socket, p.DBUser) ||
				!p.probeDatabase(ctx, client, adminOptions, socket, "root") {
				continue
			}
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				killErr := cmd.Process.Kill()
				if errors.Is(killErr, os.ErrProcessDone) {
					killErr = nil
				}
				return errors.Join(fmt.Errorf("%w: stop temporary MySQL: %w", errLNMPDatabase, err), killErr, <-done)
			}
			select {
			case err := <-done:
				if err != nil {
					return fmt.Errorf("%w: wait for temporary MySQL to shut down: %w", errLNMPDatabase, errors.Join(err, ctx.Err()))
				}
				return nil
			case <-ctx.Done():
				return errors.Join(ctx.Err(), <-done)
			}
		}
	}
}

func writeLNMPClientOptions(path, name, password string) error {
	options := "[client]\nuser=" + name + "\npassword=" + strconv.Quote(password) + "\n"
	return writeBundleFile(path, []byte(options))
}

func (p NativeLNMPProfile) probeDatabase(ctx context.Context, binary, optionFile, socket, expectedUser string) bool {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := lnmpCommand(probe, binary, "--defaults-file="+optionFile, "--socket="+socket, "--protocol=SOCKET",
		"--database="+p.Database, "--batch", "--skip-column-names", "--execute=SELECT DATABASE(), CURRENT_USER()")
	raw, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(raw)) == p.Database+"\t"+expectedUser+"@localhost"
}
