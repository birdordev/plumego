package commands

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/cmdb"
)

const cmdbUsage = "usage: cloud-manager cmdb-migrate|cmdb-sync TENANT PROJECT [--max-removals COUNT] [--approve-removals FINGERPRINT] [--retain-change-generations COUNT]|cmdb-preview TENANT PROJECT|cmdb-status TENANT PROJECT|cmdb-changes TENANT PROJECT AFTER_GENERATION [--limit COUNT] [--after-change SEQUENCE]|cmdb-export TENANT PROJECT|cmdb-verify-export TENANT PROJECT FILE"

func RunCMDB(ctx context.Context, args []string, getenv func(string) string, output io.Writer) (retErr error) {
	if len(args) == 0 {
		return errors.New(cmdbUsage)
	}
	switch args[0] {
	case "cmdb-verify-export":
		return cmdbVerifyExport(ctx, args, getenv("CLOUD_MANAGER_API_URL"), output)
	case "cmdb-consumer-migrate", "cmdb-consumer-status", "cmdb-consumer-restore", "cmdb-consumer-rebase", "cmdb-consume":
		return runCMDBConsumer(ctx, args, getenv, output)
	}
	db, err := openCMDBStorage(getenv, cmdbMirrorDatabaseURL)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, closeCMDBStorage(db)) }()
	return RunCMDBCommand(ctx, db, args, getenv("CLOUD_MANAGER_API_URL"), getenv("CLOUD_MANAGER_API_TOKEN"), output, nil)
}

func openCMDBStorage(getenv func(string) string, variable string) (*sql.DB, error) {
	dsn := getenv(variable)
	if dsn == "" {
		return nil, errors.New(variable + " is required")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid CMDB PostgreSQL configuration")
	}
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(1)
	return db, nil
}

func closeCMDBStorage(db *sql.DB) error {
	if err := db.Close(); err != nil {
		return errors.New("closing CMDB storage connection failed")
	}
	return nil
}

func RunCMDBCommand(parent context.Context, db *sql.DB, args []string, address, token string, output io.Writer, transport http.RoundTripper) error {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	if len(args) == 1 && args[0] == "cmdb-migrate" {
		if err := cmdb.Migrate(ctx, db); err != nil {
			return cmdbCommandError(err)
		}
		return nil
	}
	if len(args) < 3 || (args[0] != "cmdb-sync" && args[0] != "cmdb-changes" && len(args) != 3) ||
		!models.ValidRequestSegment(args[1]) || !models.ValidRequestSegment(args[2]) {
		return errors.New(cmdbUsage)
	}
	base, err := cmdbSource(address)
	if err != nil {
		return err
	}
	project := cmdb.Project{Tenant: args[1], Project: args[2]}
	key := cmdb.MirrorKey{Source: base.String(), Scope: project}
	store := cmdb.NewStore(db)
	var result any
	if (args[0] == "cmdb-sync" || args[0] == "cmdb-preview") && !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	switch args[0] {
	case "cmdb-sync":
		options, parseErr := cmdbSyncOptions(args[3:])
		if parseErr != nil {
			return parseErr
		}
		result, err = store.Sync(ctx, base, project, token, transport, options)
	case "cmdb-preview":
		result, err = store.PreviewRemovals(ctx, base, project, token, transport)
	case "cmdb-status":
		result, err = store.Status(ctx, key)
	case "cmdb-export":
		if err := store.Export(ctx, key, output); err != nil {
			return cmdbCommandError(err)
		}
		return nil
	case "cmdb-changes":
		query, parseErr := cmdbChangeQuery(args[3:])
		if parseErr != nil {
			return parseErr
		}
		result, err = store.Changes(ctx, key, query)
	default:
		return errors.New(cmdbUsage)
	}
	if err != nil {
		return cmdbCommandError(err)
	}
	return json.NewEncoder(output).Encode(result)
}

func cmdbSource(address string) (*url.URL, error) {
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return nil, err
	}
	if len(base.String()) > 1024 {
		return nil, errors.New("CMDB API base URL exceeds 1024 bytes")
	}
	return base, nil
}

func cmdbSyncOptions(args []string) (cmdb.SyncOptions, error) {
	usage := errors.New(cmdbUsage)
	flags := flag.NewFlagSet("cmdb-sync", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var options cmdb.SyncOptions
	policy := &options.Removals
	flags.Func("max-removals", "", func(raw string) error {
		count, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || policy.MaxRemovals != nil {
			return usage
		}
		policy.MaxRemovals = &count
		return nil
	})
	flags.Func("approve-removals", "", func(raw string) error {
		if raw == "" || policy.Fingerprint != "" {
			return usage
		}
		policy.Fingerprint = raw
		return nil
	})
	flags.Func("retain-change-generations", "", func(raw string) error {
		count, err := strconv.Atoi(raw)
		if err != nil || count < 1 || options.RetainChangeGenerations != 0 {
			return usage
		}
		options.RetainChangeGenerations = count
		return nil
	})
	if flags.Parse(args) != nil || flags.NArg() != 0 || !options.Valid() {
		return cmdb.SyncOptions{}, usage
	}
	return options, nil
}

func cmdbChangeQuery(args []string) (cmdb.ChangeQuery, error) {
	usage := errors.New(cmdbUsage)
	if len(args) == 0 {
		return cmdb.ChangeQuery{}, usage
	}
	checkpoint, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || strconv.FormatInt(checkpoint, 10) != args[0] {
		return cmdb.ChangeQuery{}, usage
	}
	options := cmdb.ChangeQuery{AfterGeneration: checkpoint}
	flags := flag.NewFlagSet("cmdb-changes", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.IntVar(&options.Limit, "limit", 50, "")
	flags.Int64Var(&options.AfterChange, "after-change", 0, "")
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || !options.Valid() {
		return cmdb.ChangeQuery{}, usage
	}
	return options, nil
}

func cmdbCommandError(err error) error {
	var status cmdb.HTTPStatusError
	if errors.As(err, &status) {
		return status
	}
	for _, public := range []error{cmdb.ErrSourceUnavailable, cmdb.ErrNoReceipt, cmdb.ErrInvalidSnapshot,
		cmdb.ErrSnapshotLimit, cmdb.ErrStaleSnapshot, cmdb.ErrRemovalLimit, cmdb.ErrRemovalFingerprint,
		cmdb.ErrChangeCursor, cmdb.ErrChangeGap, cmdb.ErrConsumerNeedsBaseline, cmdb.ErrConsumerDiverged,
		cmdb.ErrConsumerRestoreMirror,
		cmdb.ErrConsumerRebaseUnneeded, cmdb.ErrConsumerRebaseBaseline, cmdb.ErrConsumerRebaseApproval,
		context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, public) {
			return public
		}
	}
	return errors.New("CMDB storage is unavailable")
}
