//go:build !linux && !darwin

package apitest

import (
	"database/sql"
	"net/http/httptest"
	"testing"
)

func assertWorkspaceReads(t *testing.T, _ *sql.DB, _ *httptest.Server, _, _ string,
	_ func(string, string, string, string, int, any) string,
) {
	t.Helper()
}
