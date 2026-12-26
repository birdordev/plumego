package commands

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/birdordev/plumego/cmd/plumego/internal/agentmanifest"
	"github.com/birdordev/plumego/cmd/plumego/internal/executil"
	"github.com/birdordev/plumego/cmd/plumego/internal/gateprofile"
)

// runAgentsValidateDiff inspects the current git diff, selects the minimal
// sufficient gate profile from specs/gate-profiles.yaml, and runs those gates.
func runAgentsValidateDiff(ctx *Context, args []string) error {
	fs := flag.NewFlagSet("agents validate-diff", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	base := fs.String("base", "HEAD", "Git ref to diff against (e.g. HEAD, origin/main)")
	dir := fs.String("dir", ".", "Repository root directory")
	dryRun := fs.Bool("dry-run", false, "Print selected gate commands without executing them")
	timeoutStr := fs.String("timeout", "10m", "Per-command timeout")

	positionals, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return ctx.Out.Error(fmt.Sprintf("invalid flags: %v", err), 1)
	}
	if len(positionals) > 0 {
		return ctx.Out.Error(fmt.Sprintf("unexpected arguments: %v", positionals), 1)
	}

	timeout, err := time.ParseDuration(*timeoutStr)
	if err != nil {
		return ctx.Out.Error(fmt.Sprintf("invalid timeout: %v", err), 1)
	}

	repoRoot, err := agentmanifest.FindRepoRoot(*dir)
	if err != nil {
		return ctx.Out.Error(err.Error(), 1)
	}

	app, err := agentmanifest.ApplicationAt(repoRoot)
	if err != nil {
		return ctx.Out.Error(err.Error(), 1)
	}
	if app != nil {
		if _, err := app.Manifest("app"); err != nil {
			return ctx.Out.Error(err.Error(), 1)
		}
	}
	explicitBase := flagProvided(fs, "base")
	if explicitBase && *base == "" {
		return ctx.Out.Error("empty --base", 1)
	}
	if app != nil {
		prefix, err := executil.Run(context.Background(), executil.Options{Name: "git", Args: []string{"rev-parse", "--show-prefix"}, Dir: repoRoot, Timeout: 15 * time.Second})
		if err != nil || strings.TrimSpace(prefix.Stdout) != "" {
			return ctx.Out.Error("application needs its own Git root for change detection; run make gates directly", 1)
		}
	}
	if !explicitBase && unbornBranch(repoRoot) {
		*base = ""
	}
	changedFiles, err := collectChangedFiles(repoRoot, *base)
	if *base == "" {
		*base = "initial"
	}
	if err != nil {
		return ctx.Out.Error(fmt.Sprintf("collect changed files: %v (without Git, run make gates)", err), 1)
	}

	if len(changedFiles) == 0 {
		return ctx.Out.Success("no changed files detected; nothing to gate", map[string]any{
			"base": *base,
		})
	}

	return validateChanges(ctx, repoRoot, *base, changedFiles, app != nil, *dryRun, timeout)
}

type gateResult struct {
	Command  string `json:"command" yaml:"command"`
	Status   string `json:"status" yaml:"status"`
	Output   string `json:"output,omitempty" yaml:"output,omitempty"`
	Duration string `json:"duration" yaml:"duration"`
}

func runGates(ctx *Context, repoRoot string, commands []string, modPath string, timeout time.Duration) ([]gateResult, bool) {
	results := make([]gateResult, 0, len(commands))
	allPassed := true

	for _, raw := range commands {
		cmdStr := raw
		if modPath != "" {
			cmdStr = strings.ReplaceAll(raw, "{module}", modPath)
		}
		ctx.Out.Verbose(fmt.Sprintf("running in %s: %s", repoRoot, cmdStr))
		name, cmdArgs := agentmanifest.SplitCommand(raw)
		if name == "" {
			continue
		}
		if modPath != "" {
			for i, arg := range cmdArgs {
				cmdArgs[i] = strings.ReplaceAll(arg, "{module}", modPath)
			}

		}
		start := time.Now()
		result, runErr := executil.Run(context.Background(), executil.Options{
			Name:    name,
			Args:    cmdArgs,
			Dir:     repoRoot,
			Timeout: timeout,
			Gate:    true,
		})
		elapsed := time.Since(start)

		cr := gateResult{
			Command:  cmdStr,
			Duration: elapsed.Round(time.Millisecond).String(),
		}
		if runErr != nil || result.TimedOut {
			cr.Status = "failed"
			cr.Output = strings.TrimSpace(result.CombinedOutput())
			if result.TimedOut {
				cr.Output = strings.TrimSpace(fmt.Sprintf("Gate timed out after %s\n%s", timeout, cr.Output))
			} else if cr.Output == "" && runErr != nil {
				cr.Output = runErr.Error()
			}
			allPassed = false
		} else {
			cr.Status = "passed"
			if ctx.Out.IsVerbose() {
				cr.Output = strings.TrimSpace(result.CombinedOutput())
			}
		}
		results = append(results, cr)
	}

	return results, allPassed
}

// ─── git helpers ──────────────────────────────────────────────────────────────

// 仅在 HEAD 指向尚未创建的本地分支时允许空基线。
func unbornBranch(root string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ref, err := exec.CommandContext(ctx, "git", "-C", root, "symbolic-ref", "-q", "HEAD").Output()
	if err != nil || !strings.HasPrefix(string(ref), "refs/heads/") {
		return false
	}
	err = exec.CommandContext(ctx, "git", "-C", root, "show-ref", "--verify", "--quiet", strings.TrimSpace(string(ref))).Run()
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

// collectChangedFiles returns the deduplicated set of repo-relative file paths
// that differ from base, are staged, or are untracked.
func collectChangedFiles(repoRoot, base string) ([]string, error) {
	commands := [][]string{
		{"diff", "--name-only", "-z", "--no-renames", "--end-of-options", base, "--"},
		// An unstaged edit can cancel a staged change in the base-to-worktree diff.
		{"diff", "--name-only", "-z", "--no-renames", "--cached", "--"},
		{"ls-files", "-z", "--others", "--exclude-standard"},
	}
	if base == "" {
		commands[0] = []string{"ls-files", "--cached", "-z"}
	}
	seen := make(map[string]bool)
	var files []string
	for _, args := range commands {
		result, err := executil.Run(context.Background(), executil.Options{
			Name: "git", Args: args, Dir: repoRoot, Timeout: 15 * time.Second,
		})
		if err != nil {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(result.Stderr))
		}
		if result.StdoutTruncated {
			return nil, fmt.Errorf("git %s returned an incomplete file list", args[0])
		}
		for file := range strings.SplitSeq(result.Stdout, "\x00") {
			if file != "" && !seen[file] {
				seen[file] = true
				files = append(files, file)
			}
		}
	}
	return files, nil
}

// ─── module detection ─────────────────────────────────────────────────────────

// detectModules returns the primary module name and whether multiple modules
// are involved. x/* paths are treated as a single module per x/<family>.
func detectModules(changedFiles []string) (primary string, multi bool) {
	moduleSet := map[string]bool{}
	for _, f := range changedFiles {
		if !strings.Contains(f, "/") {
			moduleSet["."] = true
			continue
		}
		if m := moduleFromFilePath(f); m != "" {
			moduleSet[m] = true
		}
	}
	if len(moduleSet) == 0 {
		return "", false
	}
	if len(moduleSet) > 1 {
		// Prefer a stable root as the primary slot for profile selection.
		for _, s := range agentmanifest.KnownStableRoots() {
			if moduleSet[s] {
				return s, true
			}
		}
		for m := range moduleSet {
			return m, true
		}
	}
	for m := range moduleSet {
		return m, false
	}
	return "", false
}

// moduleFromFilePath extracts the module prefix from a repo-relative path.
//
//	"middleware/timeout/timeout.go"                         → "middleware"
//	"x/tenant/resolver.go"                                 → "x/tenant"
//	"reference/standard-service/internal/app/app_test.go"  → "reference/standard-service"
//	"specs/gate-profiles.yaml"                             → "specs"
func moduleFromFilePath(path string) string {
	path = filepath.ToSlash(path)
	parts := strings.SplitN(path, "/", 3)
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	// Group extensions by family and standalone projects by directory.
	switch parts[0] {
	case "x", "reference", "examples":
		if len(parts) >= 2 {
			return parts[0] + "/" + parts[1]
		}
	}
	return parts[0]
}

func validateChanges(ctx *Context, repoRoot, base string, changedFiles []string, application, dryRun bool, timeout time.Duration) error {
	primary, multi := detectModules(changedFiles)

	var profile gateprofile.Profile
	var profileName string
	if application {
		primary, multi = "app", false
		profileName = "application"
		profile.Commands = []string{agentmanifest.ApplicationGate}
	} else {
		gp, err := gateprofile.Load(repoRoot)
		if err != nil {
			return ctx.Out.Error(fmt.Sprintf("load gate-profiles.yaml: %v", err), 1)
		}
		profileName, profile = gateprofile.Select(gp, changedFiles, primary, multi)
	}

	// Substitute {module} placeholder in commands.
	modPath := primary
	if modPath == "" {
		modPath = "."
	}
	if dryRun {
		commands := make([]string, len(profile.Commands))
		for i, cmd := range profile.Commands {
			commands[i] = strings.ReplaceAll(cmd, "{module}", modPath)
		}

		return ctx.Out.Success(fmt.Sprintf("selected profile: %s (dry-run)", profileName), map[string]any{
			"base":          base,
			"profile":       profileName,
			"module":        primary,
			"multi_module":  multi,
			"changed_files": changedFiles,
			"commands":      commands,
			"dir":           repoRoot,
		})
	}

	results, allPassed := runGates(ctx, repoRoot, profile.Commands, modPath, timeout)
	payload := map[string]any{
		"base":          base,
		"profile":       profileName,
		"module":        primary,
		"multi_module":  multi,
		"changed_files": changedFiles,
		"results":       results,
		"dir":           repoRoot,
	}

	if allPassed {
		return ctx.Out.Success(fmt.Sprintf("all gates passed [profile: %s]", profileName), payload)
	}
	return ctx.Out.Error(fmt.Sprintf("gates failed [profile: %s]", profileName), 1, payload)
}
