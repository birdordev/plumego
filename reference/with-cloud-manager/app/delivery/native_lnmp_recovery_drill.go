package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (d *siteRecoveryDrill) bindNative(ctx context.Context, preflight bool) error {
	p := d.profile
	native := d.point.NativeLNMP
	database := d.point.Database.Manifest.Database
	if p.NativeMySQL == nil || native == nil || runtime.GOOS != "linux" || os.Geteuid() <= 0 ||
		!validMySQLPITRDatabase(strings.ToLower(database)) || native.MySQLSHA256 != p.NativeMySQL.Server.SHA256 ||
		len(filepath.Join(p.Destination, "socket", "mysql.sock")) > 103 {
		return errRecoveryDrill
	}
	parent, err := os.Lstat(filepath.Dir(p.Destination))
	if err != nil {
		return err
	}
	baseline, err := d.nativeBaseline(parent)
	if err != nil {
		return err
	}
	p.ConsoleRecovery = false
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	artifact := sum(body)
	d.approval = RestoreIntent{Name: p.Name, Version: p.Version, ArtifactSHA256: artifact,
		BaselineSHA256: baseline, SHA256: sum([]byte("native-lnmp-recovery-drill\x00" + artifact + "\x00" + baseline))}
	if !preflight {
		return nil
	}
	if err := p.NativeMySQL.verify(ctx); err != nil {
		return err
	}
	return d.verifyNativeDrillDestination(ctx)
}

func (d siteRecoveryDrill) nativeBaseline(info os.FileInfo) (string, error) {
	identity, _ := workspaceRangeStat(info)
	host, err := ServiceHostIdentity()
	if err != nil || identity == "" || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.Join(errRecoveryDrill, err)
	}
	return sum(fmt.Appendf(nil, "%s\x00%s\x00%d", host, identity, os.Geteuid())), nil
}

func (m NativeRecoveryMySQL) verify(ctx context.Context) error {
	for _, binary := range []NativeLNMPBinary{m.Server, m.Client} {
		checksum, err := pitrExecutable(ctx, binary.Path)
		if err != nil || checksum != binary.SHA256 {
			return errors.Join(errRecoveryDrill, err)
		}
	}
	return nil
}

func (d siteRecoveryDrill) verifyNativeDrillDestination(ctx context.Context) (retErr error) {
	p := d.profile
	repo, err := openRecoveryRepository(ctx, p.Repository)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	return repo.streamNativeRecoveryArtifact(ctx, d.point.NativeLNMP.Configuration, func(src io.Reader) error {
		body, err := io.ReadAll(io.LimitReader(src, 1<<20+1))
		if err != nil || len(body) > 1<<20 {
			return errors.Join(errRecoveryDrill, err)
		}
		return d.point.verifyNativeConfiguration(body, p.Destination)
	})
}

func (d siteRecoveryDrill) runNative(ctx context.Context, operation string, execute bool,
	authorize func(context.Context) error,
) (_ SiteRecoveryDrillReport, _ bool, retErr error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Minute)
	defer cancel()
	p := d.profile
	if !execute {
		report, err := d.reviewNative(ctx, operation)
		return report, false, restorePhase("readback", err)
	}
	parent, lock, err := lockDeliveryDirectory(ctx, filepath.Dir(p.Destination), errRecoveryDrill)
	if err != nil {
		return SiteRecoveryDrillReport{}, false, restorePhase("target_lock", err)
	}
	defer func() {
		retErr = errors.Join(retErr, restorePhase("target_close", errors.Join(lock.Close(), parent.Close())))
	}()
	info, err := lock.Stat()
	if err != nil {
		return SiteRecoveryDrillReport{}, false, restorePhase("baseline", err)
	}
	current, err := d.nativeBaseline(info)
	if err != nil || current != d.approval.BaselineSHA256 {
		return SiteRecoveryDrillReport{}, false, restorePhase("baseline", errors.Join(errRecoveryDrill, err))
	}
	if _, err := parent.Lstat(filepath.Base(p.Destination)); err == nil {
		report, err := d.reviewNative(ctx, operation)
		return report, false, restorePhase("readback", err)
	} else if !errors.Is(err, os.ErrNotExist) {
		return SiteRecoveryDrillReport{}, false, restorePhase("target", err)
	}
	if authorize == nil {
		return SiteRecoveryDrillReport{}, false, restorePhase("authorization", errRecoveryDrill)
	}
	return d.restoreNative(ctx, operation, authorize)
}

func (d siteRecoveryDrill) restoreNative(ctx context.Context, operation string, authorize func(context.Context) error,
) (_ SiteRecoveryDrillReport, _ bool, retErr error) {
	p := d.profile
	if err := authorize(ctx); err != nil {
		return SiteRecoveryDrillReport{}, false, restorePhase("authorization", err)
	}
	scratch, err := os.MkdirTemp(filepath.Dir(p.Destination), ".ndr-")
	if err != nil {
		return SiteRecoveryDrillReport{}, false, restorePhase("staging", err)
	}
	defer func() { retErr = errors.Join(retErr, restorePhase("cleanup", os.RemoveAll(scratch))) }()
	stage := filepath.Join(scratch, "result")
	// 在解包时从获批归档计算完整网站摘要，不以导入后的目录作为基准。
	var expectedTree string
	extract := func(src io.Reader, root *os.Root) error {
		meta := d.point.Files.Manifest
		tree, err := d.fileSpec().readArchive(ctx, src, meta.SHA256, meta.Bytes, root)
		if err != nil {
			return err
		}
		expectedTree = tree
		return nil
	}
	if _, err := stageNativeRecovery(ctx, p.Repository, p.PointID, p.PointSHA256, stage, extract); err != nil {
		return SiteRecoveryDrillReport{}, true, restorePhase("staging", err)
	}
	config, err := readPrivate(filepath.Join(stage, "configuration.json"), 1<<20)
	if err != nil {
		return SiteRecoveryDrillReport{}, true, restorePhase("configuration", err)
	}
	if err := d.point.verifyNativeConfiguration(config, p.Destination); err != nil {
		return SiteRecoveryDrillReport{}, true, restorePhase("configuration", err)
	}
	if _, err := d.fileReadback(ctx, filepath.Join(stage, "website")); err != nil {
		return SiteRecoveryDrillReport{}, true, restorePhase("sample", err)
	}
	if err := p.NativeMySQL.verify(ctx); err != nil {
		return SiteRecoveryDrillReport{}, true, restorePhase("mysql_binary", err)
	}
	if err := authorize(ctx); err != nil {
		return SiteRecoveryDrillReport{}, true, restorePhase("authorization", err)
	}
	if err := d.importNativeMySQL(ctx, stage); err != nil {
		return SiteRecoveryDrillReport{}, true, restorePhase("mysql_restore", err)
	}
	if err := mysqlPITRConfig(filepath.Join(stage, "my.cnf"), p.Destination); err != nil {
		return SiteRecoveryDrillReport{}, true, restorePhase("mysql_configuration", err)
	}
	report, err := d.publishNative(ctx, stage, operation, expectedTree, authorize)
	return report, true, err
}

func (d siteRecoveryDrill) importNativeMySQL(ctx context.Context, dir string) (retErr error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	input, err := openWorkspaceReadOnly(root, "database.sql")
	if err != nil {
		return err
	}
	m := d.profile.NativeMySQL
	mysql := isolatedMySQL{server: m.Server.Path, client: m.Client.Path}
	manifest := d.point.Database.Manifest
	hash := sha256.New()
	stream := &snapshotWriter{ctx: ctx, dst: hash, limit: manifest.Bytes}
	sql := io.TeeReader(io.LimitReader(input, manifest.Bytes+1), stream)
	_, err = mysql.run(ctx, dir, func() (time.Time, error) {
		return d.readNativeMySQL(ctx, mysql, dir, manifest.Database, sql)
	})
	if err := errors.Join(err, input.Close()); err != nil {
		return err
	}
	if stream.written != manifest.Bytes || hex.EncodeToString(hash.Sum(nil)) != manifest.SHA256 {
		return errRecoveryDrill
	}
	return root.Remove("database.sql")
}

func (d siteRecoveryDrill) readNativeMySQL(ctx context.Context, mysql isolatedMySQL, dir, database string, sql io.Reader) (time.Time, error) {
	identity, err := mysql.admin(ctx, dir, "SELECT @@global.server_uuid, @@global.datadir")
	uuid, data, ok := strings.Cut(identity, "\t")
	if err != nil || !ok || !validNativeMySQLUUID(uuid) || uuid == d.point.Database.Manifest.EngineID ||
		data != filepath.Join(dir, "data")+"/" {
		return time.Time{}, errors.Join(errRecoveryDrill, err)
	}
	if _, err := mysql.admin(ctx, dir, "CREATE DATABASE `"+database+"`"); err != nil {
		return time.Time{}, err
	}
	// 私有实例内保留源转储中的对象定义者，数据库命令在非特权操作系统身份下执行。
	client := mysql.command(ctx, dir, "root", "--database="+database)
	client.Stdin = sql
	if err := client.Run(); err != nil {
		return time.Time{}, err
	}
	p := d.profile.DatabaseSample
	query := fmt.Sprintf("START TRANSACTION READ ONLY; SELECT SHA2(CAST(`%s` AS BINARY),256) "+
		"FROM `%s`.`%s` WHERE `%s`=%d LIMIT 2; COMMIT;", p.Column, database, p.Table, p.KeyColumn, *p.Key)
	actual, err := mysql.admin(ctx, dir, query)
	if err != nil || actual != p.SHA256 {
		return time.Time{}, errors.Join(errRecoveryDrill, err)
	}
	isolated, err := mysql.isolation(ctx, dir)
	if err != nil || isolated != "1" {
		return time.Time{}, errors.Join(errRecoveryDrill, err)
	}
	return time.Now().UTC(), nil
}
