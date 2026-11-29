package commands

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/cmdb"
)

const cmdbConsumerUsage = "usage: cloud-manager cmdb-consumer-migrate|cmdb-consumer-restore TENANT PROJECT FILE|cmdb-consumer-rebase TENANT PROJECT FILE [--approve FINGERPRINT]|cmdb-consume TENANT PROJECT|cmdb-consumer-status TENANT PROJECT"

const cmdbMirrorDatabaseURL = "CLOUD_MANAGER_CMDB_DATABASE_URL"

func runCMDBConsumer(ctx context.Context, args []string, getenv func(string) string, output io.Writer) (retErr error) {
	if !ValidCMDBConsumerCommand(args) {
		return errors.New(cmdbConsumerUsage)
	}
	target, err := openCMDBStorage(getenv, "CLOUD_MANAGER_CMDB_CONSUMER_DATABASE_URL")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, closeCMDBStorage(target)) }()
	var mirror *sql.DB
	if args[0] == "cmdb-consume" || args[0] == "cmdb-consumer-rebase" ||
		(args[0] == "cmdb-consumer-restore" && getenv(cmdbMirrorDatabaseURL) != "") {
		mirror, err = openCMDBStorage(getenv, cmdbMirrorDatabaseURL)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, closeCMDBStorage(mirror)) }()
	}
	return RunCMDBConsumerCommand(ctx, target, mirror, args, getenv("CLOUD_MANAGER_API_URL"), output)
}

func ValidCMDBConsumerCommand(args []string) bool {
	if len(args) == 1 {
		return args[0] == "cmdb-consumer-migrate"
	}
	if len(args) < 3 || !models.ValidRequestSegment(args[1]) || !models.ValidRequestSegment(args[2]) {
		return false
	}
	switch args[0] {
	case "cmdb-consume", "cmdb-consumer-status":
		return len(args) == 3
	case "cmdb-consumer-restore":
		return len(args) == 4
	case "cmdb-consumer-rebase":
		return len(args) == 4 || (len(args) == 6 && args[4] == "--approve" && cmdb.ValidConsumerRebaseFingerprint(args[5]))
	default:
		return false
	}
}

func RunCMDBConsumerCommand(parent context.Context, target, mirror *sql.DB, args []string, address string, output io.Writer) error {
	if !ValidCMDBConsumerCommand(args) {
		return errors.New(cmdbConsumerUsage)
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	if args[0] == "cmdb-consumer-migrate" {
		if err := cmdb.MigrateConsumer(ctx, target); err != nil {
			return cmdbCommandError(err)
		}
		return nil
	}
	base, err := cmdbSource(address)
	if err != nil {
		return err
	}
	key := cmdb.MirrorKey{Source: base.String(), Scope: cmdb.Project{Tenant: args[1], Project: args[2]}}
	store := cmdb.NewConsumerStore(target)
	var result any
	switch args[0] {
	case "cmdb-consumer-status":
		result, err = store.Status(ctx, key)
	case "cmdb-consumer-restore", "cmdb-consumer-rebase":
		file, openErr := openCMDBExportFile(args[3])
		if openErr != nil {
			return openErr
		}
		defer func() { _ = file.Close() }()
		if args[0] == "cmdb-consumer-restore" {
			result, err = store.Restore(ctx, cmdb.NewStore(mirror), key, file)
			break
		}
		if mirror == nil {
			return errors.New("CMDB mirror storage connection is required")
		}
		approval := ""
		if len(args) == 6 {
			approval = args[5]
		}
		result, err = store.Rebase(ctx, cmdb.NewStore(mirror), key, file, approval)
	case "cmdb-consume":
		if mirror == nil {
			return errors.New("CMDB mirror storage connection is required")
		}
		result, err = store.Consume(ctx, cmdb.NewStore(mirror), key)
	}
	if err != nil {
		return cmdbCommandError(err)
	}
	return json.NewEncoder(output).Encode(result)
}
