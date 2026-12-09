package localruntime

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOperationJournalRejectsReexecutionAcrossRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	op := Operation{OperationInput: OperationInput{ID: "deploy", Plan: OperationPlan{SHA256: strings.Repeat("a", 64)}}}
	const scope = "https://control.example/v1/tenants/t/projects/p/local-connectors/dev"
	reserve := func(scope string, op Operation) (bool, error) {
		journal, err := openOperationJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = journal.root.Close() }()
		return journal.reserve(scope, op)
	}
	if first, err := reserve(scope, op); err != nil || !first {
		t.Fatalf("first dispatch reservation: %t %v", first, err)
	}
	if first, err := reserve(scope, op); err != nil || first {
		t.Fatalf("restored operation may only observe: %t %v", first, err)
	}
	mismatch := op
	mismatch.Plan.SHA256 = strings.Repeat("b", 64)
	if first, err := reserve(scope, mismatch); !errors.Is(err, errJournal) || first {
		t.Fatalf("operation ID could be reused with changed fingerprint: %t %v", first, err)
	}
	if first, err := reserve(scope+"-different", op); err != nil || !first {
		t.Fatalf("separate connector was not isolated: %t %v", first, err)
	}
	path := filepath.Join(dir, digest([]byte(scope+"\x00"+op.ID)))
	if err := os.WriteFile(path, []byte("torn"), 0600); err != nil {
		t.Fatal(err)
	}
	if first, err := reserve(scope, op); !errors.Is(err, errJournal) || first {
		t.Fatalf("torn reservation was silently overwritten: %t %v", first, err)
	}
}
