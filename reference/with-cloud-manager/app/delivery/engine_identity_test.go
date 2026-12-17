package delivery

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/kiri"
)

func TestKiriBackupIdentity(t *testing.T) {
	marker := kiri.Marker{Name: kiri.MarkerName, Scope: "local", Driver: "local", CreatedAt: time.Unix(1750000000, 0), Labels: map[string]string{"dev.plumego.kiri.instance": strings.Repeat("a", 64)}}
	expected, err := marker.Identity()
	if err != nil {
		t.Fatal(err)
	}
	docker := func(ctx context.Context, args ...string) *exec.Cmd {
		if args[0] == "info" {
			return exec.CommandContext(ctx, "echo", "kiri")
		}
		data, err := json.Marshal([]kiri.Marker{marker})
		if err != nil {
			t.Fatal(err)
		}
		return exec.CommandContext(ctx, "echo", string(data))
	}
	if verifyDockerIdentity(t.Context(), docker, expected) != nil || verifyDockerIdentity(t.Context(), docker, "kiri") == nil {
		t.Fatal("unexpected binding result")
	}
	marker.CreatedAt = marker.CreatedAt.Add(time.Second)
	if verifyDockerIdentity(t.Context(), docker, expected) == nil {
		t.Fatal("replaced volume accepted")
	}
}
