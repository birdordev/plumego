package delivery

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var nativeMySQLUUID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func validNativeMySQLUUID(value string) bool { return nativeMySQLUUID.MatchString(value) }

func (p NativeLNMPRecoveryProfile) capture(ctx context.Context, repo *snapshotRepository, units *os.Root, release nativeLNMPRelease,
	native NativeLNMPRecoverySource,
) (_ SiteRecoveryReceipt, retErr error) {
	for _, binary := range []NativeLNMPBinary{p.Client, p.Dump} {
		if !validUnitPath(binary.Path) {
			return SiteRecoveryReceipt{}, errNativeLNMPRecovery
		}
		if err := checkProjectArtifact(ctx, binary.Path, binary.SHA256, true); err != nil {
			return SiteRecoveryReceipt{}, err
		}
	}
	password, err := readLNMPPassword(p.AdminPassword)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	secretDir, err := os.MkdirTemp("/run", ".lnmp-recovery-client-")
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(secretDir)) }()
	optionFile := filepath.Join(secretDir, "client.cnf")
	if err := writeLNMPClientOptions(optionFile, "root", password); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	site := release.site
	invocations, err := lnmpInvocations(ctx, release.units)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	uuid, err := p.verifyRecoveryMySQL(ctx, site, optionFile)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	snapshotID := "lnmp-" + strings.ToLower(rand.Text())
	point := SiteRecoveryPoint{Version: 2, ID: p.ID, SourcePort: site.WebPort,
		WindowStart: time.Now().UTC(), NativeLNMP: &native}
	recording := false
	defer func() {
		if !recording {
			for _, artifact := range point.artifacts() {
				if id := artifact.Manifest.ID; id != "" {
					retErr = errors.Join(retErr, repo.root.RemoveAll(id))
				}
			}
		}
	}()
	native.Configuration, err = repo.captureRecoveryArtifact(ctx, SnapshotManifest{ID: snapshotID + "-config",
		Engine: nativeLNMPConfigEngine, EngineID: native.HostSHA256, Source: site.Name}, func(out io.Writer) error {
		receipt, err := readPrivate(filepath.Join(p.Release.Bundle, "receipt.json"), 64<<10)
		if err != nil || sum(receipt) != native.ReleaseSHA256 {
			return errors.Join(errNativeLNMPRecovery, err)
		}
		body, err := json.Marshal(nativeLNMPRecoveryConfiguration{Profile: site, Receipt: string(receipt), Files: release.files})
		if err != nil || len(body) > 1<<20 {
			return errors.Join(errNativeLNMPRecovery, err)
		}
		_, err = out.Write(body)
		return err
	})
	if err != nil {
		return SiteRecoveryReceipt{}, fmt.Errorf("capture native configuration: %w", err)
	}
	point.Files, err = repo.captureRecoveryArtifact(ctx, SnapshotManifest{ID: snapshotID + "-files",
		Engine: "website-files", Source: site.Name}, func(out io.Writer) error {
		return captureNativeWebsite(ctx, site.Content, out)
	})
	if err != nil {
		return SiteRecoveryReceipt{}, fmt.Errorf("capture native website files: %w", err)
	}
	point.Database, err = repo.captureRecoveryArtifact(ctx, SnapshotManifest{ID: snapshotID + "-mysql",
		Engine: nativeLNMPMySQLEngine, EngineID: uuid, Source: site.Name, Database: site.Database}, func(out io.Writer) error {
		current, err := p.verifyRecoveryMySQL(ctx, site, optionFile)
		if err != nil || current != uuid {
			return errors.Join(errNativeLNMPRecovery, err)
		}
		cmd := nativeRecoveryClient(ctx, p.Dump.Path, site, optionFile, "--single-transaction", "--quick", "--no-tablespaces",
			"--set-gtid-purged=OFF", "--skip-add-drop-table", "--hex-blob", "--routines", "--events", "--triggers", site.Database)
		cmd.Stdout = out
		if err := cmd.Run(); err != nil {
			return errors.Join(errors.New("native MySQL dump failed"), err)
		}
		return nil
	})
	if err != nil {
		return SiteRecoveryReceipt{}, fmt.Errorf("capture native MySQL database: %w", err)
	}
	current, err := p.verifyRecoveryMySQL(ctx, site, optionFile)
	if err != nil || current != uuid {
		return SiteRecoveryReceipt{}, errors.Join(errNativeLNMPRecovery, err)
	}
	if err := release.verifyActive(ctx, units); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	observed, err := lnmpInvocations(ctx, release.units)
	if err != nil || observed != invocations {
		return SiteRecoveryReceipt{}, errors.Join(errNativeLNMPRecovery, err)
	}
	point.WindowEnd = time.Now().UTC()
	if !point.valid() {
		return SiteRecoveryReceipt{}, errNativeLNMPRecovery
	}
	// A publication can outlive a failed directory sync.
	recording = true
	return repo.recordRecoveryPoint(ctx, point)
}

func captureNativeWebsite(ctx context.Context, path string, out io.Writer) (retErr error) {
	root, err := openLNMPConfigRoot(path)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	before, err := root.Stat(".")
	if err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	mount, err := detectWorkspaceMount(dir)
	if err := errors.Join(err, dir.Close()); err != nil {
		return err
	}
	if err := backupSnapshotTree(ctx, root, out, validSitePath, mount); err != nil {
		return err
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || before.Mode() != after.Mode() {
		return errors.Join(errNativeLNMPRecovery, err)
	}
	return nil
}

func nativeRecoveryClient(ctx context.Context, binary string, site NativeLNMPProfile, options string, args ...string) *exec.Cmd {
	socket := "/run/plumego-lnmp-" + site.Name + "-mysql/mysql.sock"
	base := []string{"--defaults-file=" + options, "--socket=" + socket, "--protocol=SOCKET"}
	cmd := lnmpCommand(ctx, binary, append(base, args...)...)
	cmd.Env = append(cmd.Env, "MYSQL_TEST_LOGIN_FILE="+filepath.Join(filepath.Dir(options), "unused.mylogin.cnf"))
	return cmd
}

func (p NativeLNMPRecoveryProfile) verifyRecoveryMySQL(ctx context.Context, site NativeLNMPProfile, options string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	const identity = `SELECT DATABASE(), CURRENT_USER(), @@GLOBAL.server_uuid, @@GLOBAL.datadir,
		@@GLOBAL.super_read_only, @@GLOBAL.performance_schema,
		(SELECT COUNT(*) FROM performance_schema.replication_connection_configuration),
		(SELECT COUNT(*) FROM performance_schema.replication_applier_configuration),
		(SELECT COUNT(*) FROM performance_schema.replication_group_members),
		(SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE' AND engine<>'InnoDB')`
	cmd := nativeRecoveryClient(ctx, p.Client.Path, site, options, "--database="+site.Database, "--batch", "--raw",
		"--skip-column-names", "--skip-reconnect", "--connect-timeout=5", "--execute="+identity)
	var body bytes.Buffer
	cmd.Stdout = &snapshotWriter{ctx: ctx, dst: &body, limit: 4096}
	if err := cmd.Run(); err != nil {
		return "", errors.Join(errNativeLNMPRecovery, err)
	}
	fields := strings.Split(strings.TrimSuffix(body.String(), "\n"), "\t")
	if len(fields) != 10 || fields[0] != site.Database || fields[1] != "root@localhost" ||
		!validNativeMySQLUUID(fields[2]) || filepath.Clean(fields[3]) != site.MySQLData ||
		strings.Join(fields[4:], ",") != "1,1,0,0,0,0" {
		return "", errors.New("native recovery requires the enrolled standalone MySQL database in super_read_only mode with InnoDB tables")
	}
	return fields[2], nil
}
