package app

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const fixtureDatabaseURL = "postgresql://fixture:private-fixture-value@localhost/cloud"

func TestDatabaseURLEnvironment(t *testing.T) {
	const variable = "CLOUD_MANAGER_DATABASE_URL"
	values := map[string]string{variable: fixtureDatabaseURL}
	getenv := func(key string) string { return values[key] }
	if value, err := databaseURL(getenv, variable); err != nil || value != fixtureDatabaseURL {
		t.Fatal("database URL environment value was not preserved")
	}
	values[variable+"_FILE"] = filepath.Join(t.TempDir(), "unused-private-path")
	if value, err := databaseURL(getenv, variable); value != "" || err == nil ||
		err.Error() != variable+" and "+variable+"_FILE cannot be set together" {
		t.Fatal("conflicting database configuration did not fail safely")
	}
}

func TestDatabaseURLFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("private database files require POSIX file permissions")
	}
	const variable = "CLOUD_MANAGER_DATABASE_URL_FILE"
	for _, tc := range []struct {
		name, contents string
		mode           os.FileMode
		valid          bool
	}{
		{"owner readable", fixtureDatabaseURL, 0400, true},
		{"newline", fixtureDatabaseURL + "\n", 0600, true},
		{"CRLF newline", fixtureDatabaseURL + "\r\n", 0600, true},
		{"public permissions", fixtureDatabaseURL, 0644, false},
		{"group permissions", fixtureDatabaseURL, 0640, false},
		{"empty", "", 0600, false},
		{"blank", "\t \r\n", 0600, false},
		{"multiline", fixtureDatabaseURL + "\n\n", 0600, false},
		{"NUL byte", fixtureDatabaseURL + "\x00", 0600, false},
		{"malformed TLS query escapes", fixtureDatabaseURL + "?sslmode=verify-ful%ll", 0600, false},
		{"oversize", strings.Repeat("x", maxDatabaseURLBytes+1), 0600, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := writeDatabaseConfigFixture(t, tc.contents, tc.mode)
			getenv := func(key string) string {
				if key == variable {
					return file
				}
				return ""
			}
			value, err := databaseURL(getenv, strings.TrimSuffix(variable, "_FILE"))
			if tc.valid {
				if err != nil || value != fixtureDatabaseURL {
					t.Fatal("valid database URL file was not read unchanged")
				}
			} else if value != "" || err == nil || err.Error() != variable+" "+errDatabaseURLFile.Error() {
				t.Fatal("invalid database URL file did not fail with a redacted error")
			}
		})
	}
}

func TestDatabaseURLFileRejectsMissingAndNonRegularFiles(t *testing.T) {
	directory := t.TempDir()
	for _, file := range []string{directory, filepath.Join(directory, "missing-private-path")} {
		if value, err := readDatabaseURLFile(file); value != "" || err != errDatabaseURLFile {
			t.Fatal("missing or nonregular database URL file did not fail safely")
		}
	}
}

func TestDatabaseURLFileStartupErrorsAreRedacted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("private database files require POSIX file permissions")
	}
	t.Setenv("CLOUD_MANAGER_DATABASE_URL", "")
	bad := writeDatabaseConfigFixture(t, fixtureDatabaseURL+"?sslmode=fixture-invalid-sslmode", 0600)
	t.Setenv("CLOUD_MANAGER_DATABASE_URL_FILE", bad)
	if err := Run(t.Context(), []string{"migrate"}); err == nil || err.Error() != "invalid PostgreSQL configuration" {
		t.Fatal("migration did not parse the configured file without exposing the contents")
	}
	t.Setenv("CLOUD_MANAGER_DATABASE_URL_FILE", writeDatabaseConfigFixture(t, fixtureDatabaseURL, 0600))
	for _, variable := range []string{"CLOUD_MANAGER_DB_MAX_OPEN_CONNS", "CLOUD_MANAGER_CONSOLE_ORIGIN", "CLOUD_MANAGER_CONSOLE_ISSUER",
		"CLOUD_MANAGER_CONSOLE_PROXY_DNS", "CLOUD_MANAGER_CONSOLE_PROXY_CA", "CLOUD_MANAGER_CONSOLE_CERT",
		"CLOUD_MANAGER_CONSOLE_KEY", "CLOUD_MANAGER_NATIVE_CONSOLE_PROFILES"} {
		t.Setenv(variable, "")
	}
	t.Setenv("CLOUD_MANAGER_OPERATION_STANDBY_DATABASE_URL", "")
	t.Setenv("CLOUD_MANAGER_OPERATION_STANDBY_DATABASE_URL_FILE", bad)
	if err := Run(t.Context(), []string{"api"}); err == nil || err.Error() != "invalid operation standby database configuration" {
		t.Fatal("API did not parse the configured standby file without exposing the contents")
	}

	profile := writeDatabaseConfigFixture(t, `{"listen":"127.0.0.1:0","require_synchronous_standby":true}`, 0600)
	values := map[string]string{archiveDatabaseVariable + "_FILE": bad}
	getenv := func(key string) string { return values[key] }
	if err := runAdmissionArchive(t.Context(), []string{"migrate"}, getenv, nil, io.Discard); err == nil ||
		err.Error() != "invalid operation admission archive database configuration" {
		t.Fatal("archive migration did not parse the configured file without exposing the contents")
	}
	values[archiveDatabaseVariable+"_FILE"] = writeDatabaseConfigFixture(t, fixtureDatabaseURL, 0600)
	values[archiveProfileVariable] = profile
	values[archiveStandbyDatabaseVariable+"_FILE"] = bad
	if err := runAdmissionArchive(t.Context(), []string{"serve"}, getenv, nil, io.Discard); err == nil ||
		err.Error() != "invalid operation admission archive standby database configuration" {
		t.Fatal("archive did not parse the configured standby file without exposing the contents")
	}
}

func writeDatabaseConfigFixture(t *testing.T, contents string, mode os.FileMode) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "private-database-url")
	if err := os.WriteFile(file, []byte(contents), mode); err != nil {
		t.Fatal(err)
	}
	return file
}
