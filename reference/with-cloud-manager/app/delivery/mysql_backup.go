package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
)

var errMySQLRestoreSnapshot = errors.New("MySQL restore requires an intact snapshot and a distinct compatible target")

const mysqlReceiptTable = "plumego_restore_receipt"
const mysqlCredentials = `MYSQL_PWD="$(cat /run/site-credentials/password)" exec "$@"`

func (db siteDatabase) mysqlCommand(ctx context.Context, id, binary string, args ...string) *exec.Cmd {
	// 口令从容器内的私有卷传给固定客户端进程，Docker 参数不包含口令。
	command := []string{"exec", "-i", id, "/bin/sh", "-ec", mysqlCredentials, "site-mysql", binary, "--no-defaults", "--protocol=socket", "--user", db.bundle.Application.Database.User}
	return db.docker(ctx, append(command, args...)...)
}

func (db siteDatabase) mysqlQuery(ctx context.Context, id, query string) (string, error) {
	result, err := db.mysqlCommand(ctx, id, "mysql", "--batch", "--skip-column-names", "--database", db.bundle.Application.Database.Name, "--execute", query).Output()
	if err != nil || len(result) > 8192 {
		return "", errors.New("cannot verify MySQL database")
	}
	return strings.TrimSpace(string(result)), nil
}

func BackupMySQL(ctx context.Context, profile string) (SnapshotManifest, error) {
	db, err := loadDatabaseTemplate(profile, "lnmp")
	if err != nil {
		return SnapshotManifest{}, err
	}
	return db.backupMySQL(ctx)
}

func (db siteDatabase) backupMySQL(ctx context.Context) (SnapshotManifest, error) {
	id, err := db.container(ctx)
	if err != nil {
		return SnapshotManifest{}, err
	}
	const unsupported = "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_type='BASE TABLE' AND engine<>'InnoDB'"
	if seen, err := db.mysqlQuery(ctx, id, unsupported); err != nil || seen != "0" {
		return SnapshotManifest{}, errors.New("mysqldump requires InnoDB tables")
	}
	app := db.bundle.Application
	meta := SnapshotManifest{ID: db.profile.BackupID, Engine: "mysql", EngineID: db.bundle.Target.EngineID,
		Source: app.Name, Image: app.Database.Image, Database: app.Database.Name}
	return writeSnapshot(ctx, db.profile.BackupRoot, meta, func(out io.Writer) error {
		cmd := db.mysqlCommand(ctx, id, "mysqldump", "--single-transaction", "--quick", "--no-tablespaces",
			"--set-gtid-purged=OFF", "--skip-add-drop-table", "--ignore-table="+app.Database.Name+"."+mysqlReceiptTable, app.Database.Name)
		cmd.Stdout = out
		if err := cmd.Run(); err != nil {
			return errors.New("MySQL logical backup failed")
		}
		current, err := db.container(ctx)
		if err != nil || current != id {
			return errors.New("MySQL container changed during backup")
		}
		return nil
	})
}

func (db siteDatabase) mysqlRestoreEligible(ctx context.Context, id string) error {
	// 只有数据库容器可以运行，恢复时不允许站点应用接入。
	if !db.recoveryDatabaseOnly(ctx, id) {
		return errors.New("stop the recovery site's PHP and nginx services before restoring")
	}
	const objects = "SELECT (SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA=DATABASE())+(SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA=DATABASE())+(SELECT COUNT(*) FROM information_schema.EVENTS WHERE EVENT_SCHEMA=DATABASE())"
	if count, err := db.mysqlQuery(ctx, id, objects); err != nil || count != "0" {
		return errors.New("MySQL restore requires an empty recovery database")
	}
	return nil
}

func (db siteDatabase) mysqlRestoreInput(ctx context.Context) (RestoreIntent, *os.File, string, error) {
	meta, file, err := openSnapshot(db.profile.BackupRoot, db.profile.BackupID)
	if err != nil {
		return RestoreIntent{}, nil, "", err
	}
	app := db.bundle.Application
	if meta.Engine != "mysql" || meta.Image != app.Database.Image || meta.Database != app.Database.Name ||
		!namePattern.MatchString(meta.Source) || !identifier(meta.EngineID) ||
		(meta.Source == app.Name && meta.EngineID == db.bundle.Target.EngineID) {
		return RestoreIntent{}, nil, "", errors.Join(errMySQLRestoreSnapshot, file.Close())
	}
	if err := verifySnapshot(ctx, file, meta); err != nil {
		return RestoreIntent{}, nil, "", errors.Join(errMySQLRestoreSnapshot, err, file.Close())
	}
	id, err := db.container(ctx)
	if err != nil {
		return RestoreIntent{}, nil, "", errors.Join(err, file.Close())
	}
	intent, err := db.mysqlRestoreIntent(meta, id)
	if err != nil {
		return RestoreIntent{}, nil, "", errors.Join(err, file.Close())
	}
	return intent, file, id, nil
}

func (db siteDatabase) mysqlRestoreIntent(meta SnapshotManifest, id string) (RestoreIntent, error) {
	bound, err := json.Marshal(struct {
		Profile  DatabaseProfile
		Target   ComposeTarget
		Digest   string
		Snapshot SnapshotManifest
	}{db.profile, db.bundle.Target, db.bundle.SHA256, meta})
	if err != nil {
		return RestoreIntent{}, err
	}
	artifact, baseline := sum(bound), sum([]byte(id))
	return RestoreIntent{Name: db.profile.Name, Version: db.profile.Version, ArtifactSHA256: artifact, BaselineSHA256: baseline,
		SHA256: sum([]byte("site-mysql-restore\x00" + artifact + "\x00" + baseline))}, nil
}

func PlanMySQLRestore(ctx context.Context, profile string) (RestoreIntent, error) {
	db, err := loadDatabaseTemplate(profile, "lnmp")
	if err != nil {
		return RestoreIntent{}, err
	}
	intent, file, id, err := db.mysqlRestoreInput(ctx)
	if err != nil {
		return RestoreIntent{}, err
	}
	if err := file.Close(); err != nil {
		return RestoreIntent{}, err
	}
	if err := db.mysqlRestoreEligible(ctx, id); err != nil {
		return RestoreIntent{}, err
	}
	return intent, nil
}

func RestoreMySQL(ctx context.Context, profile string, approved RestoreIntent, execute bool, authorize func(context.Context) error) (bool, bool) {
	ready, dispatched, err := restoreMySQL(ctx, profile, approved, approved.SHA256, execute, authorize)
	return ready && err == nil, dispatched
}

func restoreMySQL(ctx context.Context, profile string, approved RestoreIntent, witness string, execute bool, authorize func(context.Context) error) (_ bool, _ bool, retErr error) {
	db, err := loadDatabaseTemplate(profile, "lnmp")
	if err != nil {
		return false, false, err
	}
	intent, file, id, err := db.mysqlRestoreInput(ctx)
	if err != nil {
		return false, false, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if intent != approved || !hexDigestPattern.MatchString(witness) {
		return false, false, errors.New("MySQL restore approval does not match")
	}
	observe := func() bool {
		value, err := db.mysqlQuery(ctx, id, "SELECT checksum FROM "+mysqlReceiptTable)
		return err == nil && value == witness
	}
	if observe() {
		return true, false, nil
	}
	if !execute || authorize == nil {
		return false, false, nil
	}
	if err := db.mysqlRestoreEligible(ctx, id); err != nil {
		return false, false, restorePhase("database_precondition", err)
	}
	if err := authorize(ctx); err != nil {
		return false, false, err
	}
	cmd := db.mysqlCommand(ctx, id, "mysql", "--binary-mode", "--database", db.bundle.Application.Database.Name)
	receipt := "\nCREATE TABLE " + mysqlReceiptTable + " (checksum CHAR(64) PRIMARY KEY);\nINSERT INTO " + mysqlReceiptTable + " VALUES ('" + witness + "');\n"
	cmd.Stdin = io.MultiReader(file, strings.NewReader(receipt))
	if err := cmd.Run(); err != nil {
		return false, true, restorePhase("database_restore", err)
	}
	return observe(), true, nil
}
