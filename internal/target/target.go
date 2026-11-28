// Package target defines the contract between the runner and a provider
// (GitHub now, GitLab and the mirror later).
package target

import (
	"context"

	"github.com/BigGold1310/git-automation/internal/config"
)

// Kind is what a target intends to do for one repository.
type Kind string

// Action kinds shared by all targets.
const (
	Create     Kind = "create"
	CreateFork Kind = "create-fork"
	Update     Kind = "update"
	Noop       Kind = "noop"
	Skip       Kind = "skip"
	Failed     Kind = "error"   // planning failed for this repository
	Warn       Kind = "warning" // a problem that is logged but does not fail the run
)

// WarningError marks an error from Apply that should be logged as a warning and
// not fail the run (for example a fork that cannot be reconciled).
type WarningError struct{ Err error }

func (w *WarningError) Error() string { return w.Err.Error() }
func (w *WarningError) Unwrap() error { return w.Err }

// Action is one planned step for one repository.
type Action struct {
	Repo    string
	Kind    Kind
	Details []string // human readable changes, e.g. "description: \"a\" -> \"b\""
	Err     error    // set when Kind == Failed or Warn
	Data    any      // target private payload handed back to Apply
}

// Changes reports whether applying the action modifies anything.
func (a Action) Changes() bool { return a.Kind == Create || a.Kind == CreateFork || a.Kind == Update }

// PlanRequest carries the desired state.
type PlanRequest struct {
	Specs          []config.Repo // repositories to plan (already filtered by --only)
	All            []config.Repo // every configured repository
	CheckUnmanaged bool          // report remote repositories absent from All
}

// Plan is the result of planning.
type Plan struct {
	Actions  []Action
	Warnings []string
}

// Target reconciles one provider with the desired state.
type Target interface {
	Name() string
	// Plan only reads from the provider.
	Plan(ctx context.Context, req PlanRequest) (Plan, error)
	// Apply performs a planned action that Changes().
	Apply(ctx context.Context, a Action) error
}
