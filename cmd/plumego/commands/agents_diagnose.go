package commands

import (
	"flag"
	"io"

	"github.com/birdordev/plumego/cmd/plumego/internal/diagnose"
	"github.com/birdordev/plumego/cmd/plumego/internal/scaffold"
)

func runAgentsDiagnose(ctx *Context, args []string) error {
	fs := flag.NewFlagSet("agents diagnose", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("dir", ".", "Module root directory")
	threshold := fs.String("fail-on", "never", "never, warning, or error")
	var rules []string
	fs.Func("deny-import", "Disallow imports between module directories. Repeat for additional rules.", func(rule string) error { rules = append(rules, rule); return nil })
	rest, err := parseInterspersedFlags(fs, args)
	if err != nil || len(rest) > 0 || (*threshold != "never" && *threshold != "error" && *threshold != "warning") {
		return ctx.Out.Error("Invalid arguments. Check --dir, --deny-import, and --fail-on.", 1)
	}
	report, err := diagnose.Scan(*dir, scaffold.ReleaseVersion, rules)
	if err != nil {
		return ctx.Out.Error(err.Error(), 1)
	}
	if *threshold != "never" {
		for _, finding := range report.Findings {
			if finding.Severity == "error" {
				return ctx.Out.Error("Project issues require fixes", 1, report)
			}
		}
		if *threshold == "warning" && len(report.Findings) > 0 {
			return ctx.Out.Warning("Project risks require review", 2, report)
		}
	}
	return ctx.Out.Success("Read-only diagnostics complete", report)
}
