package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"

	"with-cloud-manager/internal/kiri"
)

// Kiri 的原始 ID 是常量，备份和恢复必须复核同一实例标记。
func verifyDockerIdentity(ctx context.Context, docker func(context.Context, ...string) *exec.Cmd, expected string) error {
	mismatch := errors.New("site engine identity mismatch")
	raw, err := docker(ctx, "info", "--format", "{{.ID}}").Output()
	if err != nil {
		return err
	}
	id := strings.TrimSpace(string(raw))
	if id == "kiri" && strings.HasPrefix(expected, kiri.Prefix) {
		data, err := docker(ctx, "volume", "inspect", kiri.MarkerName).Output()
		var volumes []kiri.Marker
		if err != nil || len(data) > 64<<10 || json.Unmarshal(data, &volumes) != nil || len(volumes) != 1 {
			return mismatch
		}
		bound, err := volumes[0].Identity()
		if err == nil && bound == expected {
			return nil
		}
		return mismatch
	}
	if id == "" || id == "kiri" || strings.HasPrefix(id, kiri.Prefix) || id != expected {
		return mismatch
	}
	return nil
}
