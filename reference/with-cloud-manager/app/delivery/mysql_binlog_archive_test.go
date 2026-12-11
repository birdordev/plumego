//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMySQLArchiveSequenceChecks(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for _, fixture := range []struct {
		text           string
		first, current int
		ok             bool
	}{
		{"./bin.000010\n./bin.000011\n", 10, 11, true},
		{"bin.000001\nbin.000002\n", 1, 2, true},
		{"./bin.000001\n./bin.000003\n", 0, 0, false},
		{"../bin.000001\n", 0, 0, false},
		{"./bin.000001", 0, 0, false},
		{"./bin.000001\n./other.000002\n", 0, 0, false},
	} {
		if err := os.WriteFile(filepath.Join(dir, "bin.index"), []byte(fixture.text), 0600); err != nil {
			t.Fatal(err)
		}
		first, last, err := readMySQLLogIndex(root, "bin")
		if first != fixture.first || last != fixture.current || (err == nil) != fixture.ok {
			t.Fatalf("%q: index result %d %d %v", fixture.text, first, last, err)
		}
	}
}

func TestMySQLArchiveCheckpointRejectsMissingOrForeignLog(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	identity := mysqlArchiveIdentity{"2a594cbd-23a6-4538-b545-51e2c216b33d", "bin.000031"}
	if next, err := mysqlArchiveNext(root, identity, "bin", 31); next != 31 || err != nil {
		t.Fatalf("bind empty archive: %d %v", next, err)
	}
	for _, file := range []string{"bin.000031", "bin.000033"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("test event file"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := mysqlArchiveNext(root, identity, "bin", 31); !errors.Is(err, errMySQLArchive) {
		t.Fatalf("missing archived log accepted: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin.000032"), []byte("test event file"), 0600); err != nil {
		t.Fatal(err)
	}
	if next, err := mysqlArchiveNext(root, identity, "bin", 31); next != 34 || err != nil {
		t.Fatalf("resume continuous archive: %d %v", next, err)
	}
	identity.ServerUUID = "2a594cbd-23a6-4538-b545-51e2c216b33e"
	if _, err := mysqlArchiveNext(root, identity, "bin", 31); !errors.Is(err, errMySQLArchive) {
		t.Fatalf("changed UUID accepted: %v", err)
	}
}
