package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
)

func TestPostgresDumpReader(t *testing.T) {
	if os.Getenv("CMP_TEST_DUMP_CHILD") == "1" {
		if _, err := fmt.Fprint(os.Stdout, "data"); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	cmd := func(ctx context.Context) *exec.Cmd {
		child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPostgresDumpReader$")
		child.Env = append(os.Environ(), "CMP_TEST_DUMP_CHILD=1")
		return child
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readPostgresDump(ctx, cmd(ctx), 4); !errors.Is(err, context.Canceled) || !errors.Is(err, errDatabase) {
		t.Fatalf("missing cancellation: %v", err)
	}
	if body, err := readPostgresDump(t.Context(), cmd(t.Context()), 4); err != nil || string(body) != "data" {
		t.Fatalf("exact limit: %v", err)
	}
	tooLarge := cmd(t.Context())
	if body, err := readPostgresDump(t.Context(), tooLarge, 3); err == nil || body != nil || tooLarge.ProcessState == nil {
		t.Fatal("oversize dump was accepted or not reaped")
	}
}
