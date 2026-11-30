package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/jackc/pgx/v5"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/handlers/admissionarchive"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/delivery"
)

const archiveDatabaseVariable = "CLOUD_MANAGER_ADMISSION_ARCHIVE_DATABASE_URL"
const archiveStandbyDatabaseVariable = "CLOUD_MANAGER_ADMISSION_ARCHIVE_STANDBY_DATABASE_URL"
const archiveProfileVariable = "CLOUD_MANAGER_ADMISSION_ARCHIVE_PROFILE"

func validAdmissionArchiveCommand(args []string) bool {
	if len(args) == 1 {
		return args[0] == "migrate" || args[0] == "serve"
	}
	if len(args) == 2 {
		return args[0] == "proof"
	}
	if len(args) == 3 {
		return args[0] == "audit"
	}
	return len(args) == 4 && args[0] == "export"
}

type admissionArchiveProfile struct {
	webhookListenerConfig
	Bindings                  []delivery.ArchiveBinding `json:"bindings"`
	RequireSynchronousStandby bool                      `json:"require_synchronous_standby"`
}

func runAdmissionArchive(parent context.Context, args []string, getenv func(string) string, in io.Reader, out io.Writer) (retErr error) {
	dsn, err := databaseURL(getenv, archiveDatabaseVariable)
	if err != nil {
		return err
	}
	if dsn == "" {
		return errors.New(archiveDatabaseVariable + " or " + archiveDatabaseVariable + "_FILE is required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return errors.New("invalid operation admission archive database configuration")
	}
	var profile admissionArchiveProfile
	if args[0] == "serve" {
		if err := cloud.LoadPrivateProfileWithin(getenv(archiveProfileVariable), &profile, 1<<20); err != nil {
			return err
		}
		if !profile.valid() {
			return errors.New("invalid operation admission archive listener configuration")
		}
	}
	var standby *pgx.ConnConfig
	if profile.RequireSynchronousStandby {
		dsn, err := databaseURL(getenv, archiveStandbyDatabaseVariable)
		if err != nil {
			return err
		}
		if dsn == "" {
			return errors.New(archiveStandbyDatabaseVariable + " or " + archiveStandbyDatabaseVariable + "_FILE is required for synchronous admission archives")
		}
		standby, err = pgx.ParseConfig(dsn)
		if err != nil {
			return errors.New("invalid operation admission archive standby database configuration")
		}
	}
	archive := delivery.OpenAdmissionArchive(*cfg, standby)
	defer func() {
		if err := archive.Close(); err != nil {
			retErr = errors.Join(retErr, errors.New("closing operation admission archive database failed"))
		}
	}()
	if args[0] == "serve" {
		handler, err := admissionarchive.New(archive, profile.Bindings)
		if err != nil {
			return err
		}
		return serveWebhookListener(parent, handler, profile.webhookListenerConfig, "operation admission archive")
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if args[0] == "proof" {
		return commands.RunAdmissionArchiveProof(ctx, archive, args[1], in, out)
	}
	if args[0] == "audit" {
		cutoff, err := time.Parse(time.RFC3339Nano, args[2])
		if err != nil {
			return delivery.ErrArchiveWindow
		}
		return commands.RunAdmissionArchiveAudit(ctx, archive, args[1], cutoff, in, out)
	}
	if args[0] == "migrate" {
		if err := archive.Migrate(ctx); err != nil {
			return errors.New("operation admission archive migration failed")
		}
		return nil
	}
	from, fromErr := time.Parse(time.RFC3339Nano, args[2])
	through, throughErr := time.Parse(time.RFC3339Nano, args[3])
	if fromErr != nil || throughErr != nil {
		return delivery.ErrArchiveWindow
	}
	result, err := archive.Export(ctx, args[1], from, through)
	if errors.Is(err, delivery.ErrArchiveWindow) || errors.Is(err, delivery.ErrArchiveLimit) || errors.Is(err, delivery.ErrArchiveConflict) {
		return err
	}
	if err != nil {
		return errors.New("operation admission archive is unavailable")
	}
	return json.NewEncoder(out).Encode(result)
}
