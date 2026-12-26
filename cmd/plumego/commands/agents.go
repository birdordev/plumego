package commands

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/birdordev/plumego/cmd/plumego/internal/agentmanifest"
	"github.com/birdordev/plumego/cmd/plumego/internal/output"
	"github.com/birdordev/plumego/cmd/plumego/internal/taskbundle"
	"gopkg.in/yaml.v3"
)

// AgentsCmd provides agent-oriented subcommands for the agent workflow.
type AgentsCmd struct{}

func (c *AgentsCmd) Name() string { return "agents" }

type agentCommand struct {
	name, usage, summary, example string
	run                           func(*Context, []string) error
}

func agentCommands() []agentCommand {
	return []agentCommand{
		{"diagnose", "[--deny-import from=to] [--fail-on never|warning|error]", "Inspect a Go module for architecture and upgrade risks without writing files. Findings are advisory by default.", "--dir . --fail-on error", runAgentsDiagnose},
		{"verify", "--changed <module> [--timeout 120s]", "Run validation commands for the specified module.", "--changed app", runAgentsVerify},
		{"explain", "--module <module>", "Show responsibilities, boundaries, and editing guidance.", "--module core", runAgentsExplain},
		{"bundle", "--task <type> --module <path> [--output <file>]", "Generate a task context and optionally write it to a file.", "--task http_endpoint --module app", runAgentsBundle},
		{"validate-diff", "[--base <ref>] [--dry-run] [--timeout 10m]", "Select gates from the Git diff. Use --dry-run to preview them.", "--dry-run", runAgentsValidateDiff},
		{"route", "(--task <type> | --path <file>)", "Find the module, documentation, and change steps for a task or file.", "--task http_endpoint", runAgentsRoute},
		{"list-modules", "[--layer <layer>]", "List modules, status, and risks by layer.", "--layer stable", runAgentsListModules},
	}
}

func (c *AgentsCmd) Short() string { return "Diagnose projects, route tasks, and run validation gates" }
func (c *AgentsCmd) Help() CommandHelp {
	var names []string
	var h CommandHelp
	for _, cmd := range agentCommands() {
		names = append(names, cmd.name)
		h.Subcommands = append(h.Subcommands, HelpItem{cmd.name + " " + cmd.usage, cmd.summary})
		h.Examples = append(h.Examples, "plumego agents "+cmd.name+" "+cmd.example)
	}
	h.Args = "<" + strings.Join(names, "|") + "> [--dir <path>] [command-flags]"
	return h
}

func unknownAgent(out *output.Formatter, name string) error {
	return out.Error(fmt.Sprintf("unknown agents subcommand: %s", name), 1, map[string]any{"hint": "run plumego agents --help"})
}

func agentHelp(out *output.Formatter, name string) error {
	for _, cmd := range agentCommands() {
		if cmd.name != name {
			continue
		}
		usage := "plumego [global-flags] agents " + name + " [--dir <path>] " + cmd.usage
		example := "plumego --format json agents " + name + " " + cmd.example
		return printHelp(out, "Command help", map[string]any{
			"kind": "command", "command": "agents", "subcommand": name,
			"help": "Usage:\n  " + usage + "\n\n" + cmd.summary + "\n\nExamples:\n  " + example + "\n" + globalHelpFooter(),
		})
	}
	return unknownAgent(out, name)
}

func (c *AgentsCmd) Run(ctx *Context, args []string) error {
	if len(args) == 0 {
		return ctx.Out.Error("agents requires a subcommand", 1, map[string]any{"hint": "run plumego agents --help"})
	}
	for _, cmd := range agentCommands() {
		if cmd.name == args[0] {
			return cmd.run(ctx, args[1:])
		}
	}
	return unknownAgent(ctx.Out, args[0])
}

// ─── verify ───────────────────────────────────────────────────────────────────

func runAgentsVerify(ctx *Context, args []string) error {
	fs := flag.NewFlagSet("agents verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	changed := fs.String("changed", "", "Module path to verify (e.g. log, middleware, x/rest)")
	dir := fs.String("dir", ".", "Repository root directory")
	timeoutStr := fs.String("timeout", "120s", "Per-command timeout")

	positionals, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return ctx.Out.Error(fmt.Sprintf("invalid flags: %v", err), 1)
	}
	if len(positionals) > 0 {
		return ctx.Out.Error(fmt.Sprintf("unexpected arguments: %v", positionals), 1)
	}
	if *changed == "" {
		return ctx.Out.Error("--changed is required", 1, map[string]any{
			"hint": "plumego agents verify --changed <module>",
		})
	}

	timeout, err := time.ParseDuration(*timeoutStr)
	if err != nil {
		return ctx.Out.Error(fmt.Sprintf("invalid timeout: %v", err), 1)
	}

	repoRoot, err := agentmanifest.FindRepoRoot(*dir)
	if err != nil {
		return ctx.Out.Error(err.Error(), 1)
	}

	manifest, err := agentmanifest.Load(repoRoot, *changed)
	if err != nil {
		return ctx.Out.Error(err.Error(), 1)
	}

	if len(manifest.TestCommands) == 0 {
		return ctx.Out.Error(fmt.Sprintf("module %s has no test_commands in module.yaml", *changed), 1)
	}

	results, allPassed := runGates(ctx, repoRoot, manifest.TestCommands, "", timeout)
	payload := map[string]any{
		"module":   *changed,
		"dir":      repoRoot,
		"commands": results,
	}

	if allPassed {
		return ctx.Out.Success(fmt.Sprintf("all gates passed for module: %s", *changed), payload)
	}
	return ctx.Out.Error(fmt.Sprintf("one or more gates failed for module: %s", *changed), 1, payload)
}

// ─── explain ──────────────────────────────────────────────────────────────────

func runAgentsExplain(ctx *Context, args []string) error {
	fs := flag.NewFlagSet("agents explain", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	module := fs.String("module", "", "Module path to explain (e.g. core, middleware, x/rest)")
	dir := fs.String("dir", ".", "Repository root directory")

	positionals, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return ctx.Out.Error(fmt.Sprintf("invalid flags: %v", err), 1)
	}
	if len(positionals) > 0 {
		return ctx.Out.Error(fmt.Sprintf("unexpected arguments: %v", positionals), 1)
	}
	if *module == "" {
		return ctx.Out.Error("--module is required", 1, map[string]any{
			"hint": "plumego agents explain --module <module>",
		})
	}

	repoRoot, err := agentmanifest.FindRepoRoot(*dir)
	if err != nil {
		return ctx.Out.Error(err.Error(), 1)
	}

	m, err := agentmanifest.Load(repoRoot, *module)
	if err != nil {
		return ctx.Out.Error(err.Error(), 1)
	}

	payload := map[string]any{
		"name":              m.Name,
		"path":              m.Path,
		"layer":             m.Layer,
		"status":            m.Status,
		"owner":             m.Owner,
		"risk":              m.Risk,
		"summary":           m.Summary,
		"responsibilities":  m.Responsibilities,
		"non_goals":         m.NonGoals,
		"allowed_imports":   m.AllowedImports,
		"forbidden_imports": m.ForbiddenImports,
		"test_commands":     m.TestCommands,
		"stop_conditions":   m.StopConditions,
		"agent_hints":       m.AgentHints,
	}

	if ctx.Out.IsVerbose() {
		payload["entrypoint_reads"] = m.EntrypointReads
		payload["review_checklist"] = m.ReviewChecklist
		payload["change_risks"] = m.ChangeRisks
		payload["public_entrypoints"] = m.PublicEntrypoints
	}

	return ctx.Out.Success(fmt.Sprintf("module manifest: %s", m.Name), payload)
}

// ─── bundle ───────────────────────────────────────────────────────────────────

func runAgentsBundle(ctx *Context, args []string) error {
	fs := flag.NewFlagSet("agents bundle", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	taskType := fs.String("task", "", "Task type from task-routing.yaml (e.g. http_endpoint, middleware, bugfix_triage)")
	modulePath := fs.String("module", "", "Module path to work in (e.g. x/tenant, middleware, core)")
	dir := fs.String("dir", ".", "Repository root directory")
	output := fs.String("output", "", "Write bundle to file instead of stdout (e.g. .local/agent-bundle.yaml)")

	positionals, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return ctx.Out.Error(fmt.Sprintf("invalid flags: %v", err), 1)
	}
	if len(positionals) > 0 {
		return ctx.Out.Error(fmt.Sprintf("unexpected arguments: %v", positionals), 1)
	}
	if *taskType == "" {
		return ctx.Out.Error("--task is required", 1, map[string]any{
			"hint":    "plumego agents bundle --task <type> --module <path>",
			"example": "plumego agents bundle --task http_endpoint --module x/tenant",
		})
	}
	if *modulePath == "" {
		return ctx.Out.Error("--module is required", 1, map[string]any{
			"hint":    "plumego agents bundle --task <type> --module <path>",
			"example": "plumego agents bundle --task http_endpoint --module x/tenant",
		})
	}

	repoRoot, err := agentmanifest.FindRepoRoot(*dir)
	if err != nil {
		return ctx.Out.Error(err.Error(), 1)
	}

	b, err := taskbundle.Generate(repoRoot, *taskType, *modulePath)
	if err != nil {
		return ctx.Out.Error(fmt.Sprintf("generate bundle: %v", err), 1)
	}

	// Write to file when --output is specified: always raw YAML (file artifact).
	if *output != "" {
		f, err := os.Create(*output)
		if err != nil {
			return ctx.Out.Error(fmt.Sprintf("create output file: %v", err), 1)
		}
		defer f.Close()
		enc := yaml.NewEncoder(f)
		enc.SetIndent(2)
		if err := enc.Encode(b); err != nil {
			return ctx.Out.Error(fmt.Sprintf("encode bundle: %v", err), 1)
		}
		if err := enc.Close(); err != nil {
			return ctx.Out.Error(fmt.Sprintf("flush bundle: %v", err), 1)
		}
		return ctx.Out.Success(fmt.Sprintf("bundle written to %s", *output), map[string]any{
			"task":   *taskType,
			"module": *modulePath,
			"output": *output,
		})
	}

	// No --output: machine formats (json/yaml) wrap in commandResult envelope;
	// text mode streams raw YAML for human readability.
	if ctx.Out.Format() != "text" {
		return ctx.Out.Success(fmt.Sprintf("bundle: %s / %s", *taskType, *modulePath), map[string]any{
			"task":   *taskType,
			"module": *modulePath,
			"bundle": b,
		})
	}

	if ctx.Out.IsQuiet() {
		return nil
	}
	enc := yaml.NewEncoder(os.Stdout)
	enc.SetIndent(2)
	if err := enc.Encode(b); err != nil {
		return ctx.Out.Error(fmt.Sprintf("encode bundle: %v", err), 1)
	}
	return enc.Close()
}
