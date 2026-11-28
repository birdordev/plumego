package models

import (
	"runtime/debug"
	"strings"
	"testing"
)

func TestBuildRevisionRequiresCleanGitBuildMetadata(t *testing.T) {
	commit := strings.Repeat("c", 40)
	for _, test := range []struct {
		name, vcs, revision, modified, want string
	}{
		{"clean", "git", commit, "false", commit},
		{"dirty", "git", commit, "true", ""},
		{"no-metadata", "", "", "", ""},
		{"missing-clean-status", "git", commit, "", ""},
		{"unknown-vcs", "hg", commit, "false", ""},
		{"invalid-commit", "git", "branch", "false", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			revision := cleanGitRevision([]debug.BuildSetting{{Key: "vcs", Value: test.vcs},
				{Key: "vcs.revision", Value: test.revision}, {Key: "vcs.modified", Value: test.modified}})
			if revision != test.want {
				t.Fatalf("revision=%q want %q", revision, test.want)
			}
		})
	}
}
