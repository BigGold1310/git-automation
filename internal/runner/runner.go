// Package runner orchestrates targets: plan, optionally apply, summarise.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/BigGold1310/git-automation/internal/config"
	"github.com/BigGold1310/git-automation/internal/report"
	"github.com/BigGold1310/git-automation/internal/target"
)

// Exit codes.
const (
	ExitOK     = 0
	ExitFailed = 1 // at least one repository or target failed
	ExitUsage  = 2 // bad flags or config
)

// Options are the run flags.
type Options struct {
	DryRun bool
	Only   string // restrict to one repository name; empty means all
}

// Run reconciles every target and prints a summary to out. It returns an exit code.
func Run(ctx context.Context, specs []config.Repo, targets []target.Target, opts Options, log *slog.Logger, out io.Writer) int {
	selected := specs
	if opts.Only != "" {
		selected = filter(specs, opts.Only)
		if len(selected) == 0 {
			log.Error("--only does not match any configured repository", "only", opts.Only)
			return ExitUsage
		}
	}

	cells := map[string][]string{} // repo -> one cell per target
	for _, s := range selected {
		cells[s.Name] = make([]string, len(targets))
	}
	failures := 0
	names := make([]string, len(targets))

	for i, t := range targets {
		names[i] = t.Name()
		failures += runTarget(ctx, t, i, specs, selected, opts, log, cells)
	}

	rows := make([]report.Row, 0, len(selected))
	for _, s := range selected {
		rows = append(rows, report.Row{Repo: s.Name, Cells: cells[s.Name]})
	}
	fmt.Fprintln(out)
	report.Table(out, names, rows)
	if opts.DryRun {
		fmt.Fprintln(out, "\ndry run: nothing was changed")
	}
	if failures > 0 {
		fmt.Fprintf(out, "\n%d failure(s)\n", failures)
		return ExitFailed
	}
	return ExitOK
}

func runTarget(ctx context.Context, t target.Target, col int, all, selected []config.Repo, opts Options, log *slog.Logger, cells map[string][]string) int {
	plan, err := t.Plan(ctx, target.PlanRequest{Specs: selected, All: all, CheckUnmanaged: opts.Only == ""})
	if err != nil {
		log.Error("planning failed", "target", t.Name(), "err", err)
		for _, s := range selected {
			cells[s.Name][col] = "error: " + oneLine(err.Error())
		}
		return 1
	}
	for _, w := range plan.Warnings {
		log.Warn(w)
	}
	failures := 0
	for _, a := range plan.Actions {
		cell, failed := handle(ctx, t, a, opts, log)
		cells[a.Repo][col] = cell
		if failed {
			failures++
		}
	}
	return failures
}

// handle logs and (unless dry-run) applies one action; it returns the summary cell.
func handle(ctx context.Context, t target.Target, a target.Action, opts Options, log *slog.Logger) (string, bool) {
	l := log.With("target", t.Name(), "repo", a.Repo)
	switch {
	case a.Kind == target.Warn:
		l.Warn("cannot reconcile", "err", a.Err)
		return "warning: " + oneLine(a.Err.Error()), false
	case a.Kind == target.Failed:
		l.Error("cannot plan", "err", a.Err)
		return "error: " + oneLine(a.Err.Error()), true
	case !a.Changes():
		l.Info(string(a.Kind), "details", strings.Join(a.Details, "; "))
		return string(a.Kind), false
	case opts.DryRun:
		l.Info("would "+string(a.Kind), "details", strings.Join(a.Details, "; "))
		return string(a.Kind) + " (planned)", false
	}
	l.Info(string(a.Kind), "details", strings.Join(a.Details, "; "))
	if err := t.Apply(ctx, a); err != nil {
		var w *target.WarningError
		if errors.As(err, &w) {
			l.Warn("apply incomplete", "err", err)
			return "warning: " + oneLine(err.Error()), false
		}
		l.Error("apply failed", "err", err)
		return "error: " + oneLine(err.Error()), true
	}
	return string(a.Kind) + " ok", false
}

func filter(specs []config.Repo, name string) []config.Repo {
	var out []config.Repo
	for _, s := range specs {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		s = s[:117] + "..."
	}
	return s
}
