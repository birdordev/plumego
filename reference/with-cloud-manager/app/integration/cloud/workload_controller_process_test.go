package cloudtest

import (
	"context"
	"database/sql"
	"debug/buildinfo"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"with-cloud-manager/app/models"
)

const workloadControllerTestBinary = "CLOUD_MANAGER_TEST_WORKLOAD_CONTROLLER_BINARY"

type workloadControllerProcess struct {
	binary, revision, dsn string
}

func readWorkloadControllerProcess(t *testing.T, db *sql.DB) workloadControllerProcess {
	t.Helper()
	binary := os.Getenv(workloadControllerTestBinary)
	if binary == "" {
		return workloadControllerProcess{}
	}
	return workloadControllerProcess{binary: binary, revision: cleanProcessRevision(t, binary), dsn: testSchemaProcessDSN(t, db)}
}

func cleanProcessRevision(t *testing.T, binary string) string {
	t.Helper()
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	settings := make(map[string]string, len(info.Settings))
	for _, setting := range info.Settings {
		settings[setting.Key] = setting.Value
	}
	revision := settings["vcs.revision"]
	if settings["vcs"] != "git" || settings["vcs.modified"] != "false" || !models.ValidBuildRevision(revision) {
		t.Fatal("process fixture needs a clean Git build")
	}
	return revision
}

func testSchemaProcessDSN(t *testing.T, db *sql.DB) string {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	dsn := os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL")
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		target, err := url.Parse(dsn)
		if err != nil {
			t.Fatal("invalid PostgreSQL test URL")
		}
		query := target.Query()
		query.Set("search_path", schema)
		target.RawQuery = query.Encode()
		dsn = target.String()
	} else {
		dsn += " search_path=" + schema
	}
	return dsn
}

func (p workloadControllerProcess) run(ctx context.Context, profiles string, output io.Writer) error {
	cmd := exec.CommandContext(ctx, p.binary, "workload-controller")
	cmd.Env = append(rolloutProcessEnv(p.dsn, ""), "CLOUD_MANAGER_CONTROLLER_PROFILES="+profiles, "CLOUD_MANAGER_CONTROLLER_DISPATCH_LOG=1")
	cmd.Stdout, cmd.Stderr = output, output
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
