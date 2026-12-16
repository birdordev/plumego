//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSnapshotRetentionGuardsReclaim(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct{ name, reason string }{
		{"extra", "unexpected_layout"}, {"extra-retired", "unexpected_layout"}, {"corrupt", "payload_unverified"},
		{"missing-manifest", "manifest_unverified"}, {"wrong-id-pin", "protected"}, {"payload-removed", ""},
		{"duplicate", "retirement_collision"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := SnapshotRepositoryPolicy{Version: 1, RetainDays: 1, RetainLast: 1}
			root := privateRepositoryFixture(t, policy)
			for i, id := range []string{"latest", "old"} {
				meta, err := createRepositoryFixture(t.Context(), root, SnapshotManifest{ID: id, Engine: "website-files", Source: "site"}, id)
				if err != nil {
					t.Fatal(err)
				}
				meta.CreatedAt = now.AddDate(0, 0, -i*5)
				writeRepositoryFixtureJSON(t, filepath.Join(root, id, "manifest.json"), meta)
			}
			before, err := PlanSnapshotRetention(t.Context(), root, now)
			if err != nil || len(before.Remove) != 1 {
				t.Fatalf("基线预览 %+v %v", before, err)
			}
			name := snapshotRetiredPrefix + before.Remove[0].ManifestSHA256
			dir := filepath.Join(root, name)
			old := filepath.Join(root, "old")
			switch tc.name {
			case "extra":
				dir = old
				name = "old"
			case "duplicate":
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				name = "old"
			default:
				if err := os.Rename(old, dir); err != nil {
					t.Fatal(err)
				}
			}
			payload := filepath.Join(dir, "payload")
			extra := filepath.Join(dir, "extra", "keep")
			switch tc.name {
			case "extra", "extra-retired":
				if err := os.Mkdir(filepath.Dir(extra), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(extra, []byte("preserve"), 0600); err != nil {
					t.Fatal(err)
				}
			case "missing-manifest":
				if err := os.Remove(filepath.Join(dir, "manifest.json")); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				if err := os.WriteFile(payload, []byte("bad"), 0600); err != nil {
					t.Fatal(err)
				}
			case "wrong-id-pin":
				policy.Protected = []SnapshotRetentionPin{{ID: "old", ManifestSHA256: strings.Repeat("a", 64)}}
				writeRepositoryFixtureJSON(t, filepath.Join(root, snapshotPolicyFile), policy)
			case "payload-removed":
				if err := os.Remove(payload); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := ApplySnapshotRetention(t.Context(), root, before.SHA256, now); err == nil {
				t.Fatal("过期计划未被拒绝")
			}
			plan, err := PlanSnapshotRetention(t.Context(), root, now)
			if err != nil || len(plan.Remove) != 0 {
				t.Fatalf("预览异常 %+v %v", plan, err)
			}
			if tc.reason != "" && (!slices.Contains(plan.Blocked, SnapshotReclaimIssue{name, tc.reason}) || len(plan.Retired) != 0) {
				t.Fatalf("缺少阻塞原因 %+v", plan)
			}
			result, err := ApplySnapshotRetention(t.Context(), root, plan.SHA256, now)
			if err != nil {
				t.Fatal(err)
			}
			if tc.reason == "" {
				if !slices.Contains(result.Reclaimed, name) {
					t.Fatal("清单未回收")
				}
				if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("目录仍存在 %v", err)
				}
				return
			}
			if !slices.Equal(result.Blocked, plan.Blocked) {
				t.Fatal("执行回执缺少阻塞项")
			}
			if len(result.Reclaimed) > 0 {
				t.Fatal("阻塞目录被回收")
			}
			if tc.name == "duplicate" {
				payload = filepath.Join(old, "payload")
			}
			if _, err := os.Stat(payload); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(tc.name, "extra") {
				if data, err := os.ReadFile(extra); err != nil || string(data) != "preserve" {
					t.Fatalf("额外文件被修改 %v", err)
				}
			}
		})
	}
}

func TestSnapshotRetentionLegacyReclaim(t *testing.T) {
	root := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1, RetainDays: 1, RetainLast: 1})
	now := time.Now().UTC()
	raw := []byte("example")
	meta := DatabaseSnapshot{ID: "legacy", Engine: "postgres", Source: "site", Database: "example", CreatedAt: now,
		Image: "postgres@sha256:" + strings.Repeat("a", 64), SQLSHA256: sum(raw), Bytes: len(raw)}
	dir := filepath.Join(root, meta.ID)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeRepositoryFixtureJSON(t, filepath.Join(dir, "bundle.json"), meta)
	body, err := os.ReadFile(filepath.Join(dir, "bundle.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "database.sql"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	name := snapshotRetiredPrefix + sum(body)
	if err := os.Rename(dir, filepath.Join(root, name)); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanSnapshotRetention(t.Context(), root, now)
	if err != nil || !slices.Contains(plan.Retired, name) {
		t.Fatalf("旧版清单预览异常 %+v %v", plan, err)
	}
	if _, err := ApplySnapshotRetention(t.Context(), root, plan.SHA256, now); err != nil {
		t.Fatal(err)
	}
	usage, err := InspectSnapshotRepository(t.Context(), root)
	if err != nil || usage.RetiredBytes != 0 {
		t.Fatalf("配额未释放 %+v %v", usage, err)
	}
}
