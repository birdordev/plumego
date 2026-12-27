package orders

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Each child holds the same event in memory. No database lock is held at
// either barrier, so the parent can inspect committed state before the crash.
func TestCancellationProcess(t *testing.T) {
	mode := os.Getenv("PLUMEGO_CANCELLATION_PROCESS")
	if mode == "" {
		t.Skip("subprocess only")
	}
	db, err := sql.Open("sqlite", os.Getenv("PLUMEGO_ORDER_TEST_DB")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	event, err := nextCancellation(ctx, db)
	if err != nil || event.org != "red" || event.id != 1 {
		t.Fatal("expected the first cancellation", err)
	}
	switch mode {
	case "writer":
		if err := event.receive(ctx, db); err != nil {
			t.Fatal(err)
		}
	case "recovery":
	default:
		t.Fatal("invalid subprocess role")
	}
	fmt.Println("ready")
	var signal [1]byte
	if _, err := io.ReadFull(os.Stdin, signal[:]); err != nil || mode != "recovery" {
		t.Fatal("unexpected release", err)
	}
	if err := event.deliver(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := dispatchCancellation(ctx, db); err != nil {
		t.Fatal(err)
	}
}

func startConsumer(t *testing.T, ctx context.Context, path, mode string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCancellationProcess$")
	cmd.Env = append(os.Environ(), "PLUMEGO_CANCELLATION_PROCESS="+mode, "PLUMEGO_ORDER_TEST_DB="+path)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = input.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	if line, err := bufio.NewReader(output).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("%s failed before barrier: %v", mode, err)
	}
	return cmd, input
}

func TestTwoProcessCancellationRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "orders.db")
	db := openOrders(t, path)
	if _, err := db.Exec(`INSERT INTO order_members VALUES ('red','alice','operator'),('blue','alice','operator');
		INSERT INTO orders VALUES ('red',1,'open'),('blue',1,'open')`); err != nil {
		t.Fatal(err)
	}
	for _, org := range []string{"red", "blue"} {
		sendOrderRequest(t, db, "POST", "/orgs/"+org+"/orders/1/cancel", 200)
	}
	writer, _ := startConsumer(t, ctx, path, "writer")
	checkCancellation(t, db, "red", orderSnapshot{"cancelled", 1, 1, 1, 0, 1})
	recovery, resume := startConsumer(t, ctx, path, "recovery")
	checkCancellation(t, db, "red", orderSnapshot{"cancelled", 1, 1, 2, 0, 1})
	checkCancellation(t, db, "blue", orderSnapshot{"cancelled", 1, 1, 0, 0, 0})
	if err := writer.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Wait(); err == nil || ctx.Err() != nil {
		t.Fatal("writer did not crash at the barrier")
	}
	if _, err := resume.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	if err := recovery.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openOrders(t, path)
	checkCancellation(t, db, "red", orderSnapshot{"cancelled", 1, 1, 2, 1, 1})
	checkCancellation(t, db, "blue", orderSnapshot{"cancelled", 1, 1, 1, 1, 1})
}
