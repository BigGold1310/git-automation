// Command reconcile provisions GitHub repositories from repos.yaml.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"

	"github.com/BigGold1310/git-automation/internal/config"
	"github.com/BigGold1310/git-automation/internal/github"
	"github.com/BigGold1310/git-automation/internal/report"
	"github.com/BigGold1310/git-automation/internal/runner"
	"github.com/BigGold1310/git-automation/internal/target"
)

// version is set at build time (see .ko.yaml).
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// run is main without process globals so it can be tested.
func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reconcile", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		cfgPath     = fs.String("config", "repos.yaml", "path to the config file")
		dryRun      = fs.Bool("dry-run", false, "only log the planned actions, change nothing")
		only        = fs.String("only", "", "restrict the run to one repository name")
		verbose     = fs.Bool("verbose", false, "debug logging")
		showVersion = fs.Bool("version", false, "print the version and exit")
	)
	if err := fs.Parse(args); err != nil {
		return runner.ExitUsage
	}
	if *showVersion {
		fmt.Fprintln(stdout, version)
		return runner.ExitOK
	}

	token := getenv("GH_PROVISION_TOKEN")
	logOut := report.NewRedactingWriter(stderr, token)
	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: level}))

	specs, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(logOut, err)
		return runner.ExitUsage
	}
	if token == "" {
		fmt.Fprintln(stderr, "GH_PROVISION_TOKEN is not set")
		return runner.ExitUsage
	}
	client, err := github.NewClient(token, getenv("GITHUB_API_URL"))
	if err != nil {
		fmt.Fprintln(logOut, "create GitHub client:", err)
		return runner.ExitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	targets := []target.Target{github.New(client, log)}
	return runner.Run(ctx, specs, targets, runner.Options{DryRun: *dryRun, Only: *only}, log, stdout)
}
