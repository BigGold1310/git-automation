package runner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/BigGold1310/git-automation/internal/config"
	"github.com/BigGold1310/git-automation/internal/target"
)

type fakeTarget struct {
	plan    target.Plan
	planErr error
	applyBy map[string]error
	applied []string
	lastReq target.PlanRequest
}

func (f *fakeTarget) Name() string { return "fake" }
func (f *fakeTarget) Plan(_ context.Context, r target.PlanRequest) (target.Plan, error) {
	f.lastReq = r
	return f.plan, f.planErr
}
func (f *fakeTarget) Apply(_ context.Context, a target.Action) error {
	f.applied = append(f.applied, a.Repo)
	return f.applyBy[a.Repo]
}

func specs(names ...string) []config.Repo {
	var out []config.Repo
	for _, n := range names {
		out = append(out, config.Repo{Name: n})
	}
	return out
}

func run(t *testing.T, ft *fakeTarget, all []config.Repo, opts Options) (int, string) {
	t.Helper()
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	code := Run(context.Background(), all, []target.Target{ft}, opts, log, &out)
	return code, out.String()
}

func TestDryRunAppliesNothing(t *testing.T) {
	ft := &fakeTarget{plan: target.Plan{Actions: []target.Action{
		{Repo: "a", Kind: target.Create}, {Repo: "b", Kind: target.Noop},
	}}}
	code, out := run(t, ft, specs("a", "b"), Options{DryRun: true})
	if code != ExitOK || len(ft.applied) != 0 {
		t.Fatalf("code=%d applied=%v", code, ft.applied)
	}
	if !strings.Contains(out, "create (planned)") || !strings.Contains(out, "dry run") {
		t.Errorf("summary:\n%s", out)
	}
}

func TestContinuesAfterFailureAndExitsNonZero(t *testing.T) {
	ft := &fakeTarget{
		plan: target.Plan{Actions: []target.Action{
			{Repo: "a", Kind: target.Update}, {Repo: "b", Kind: target.Update}, {Repo: "c", Kind: target.Failed, Err: errors.New("boom")},
		}},
		applyBy: map[string]error{"a": errors.New("api said no")},
	}
	code, out := run(t, ft, specs("a", "b", "c"), Options{})
	if code != ExitFailed {
		t.Fatalf("code = %d", code)
	}
	if strings.Join(ft.applied, ",") != "a,b" {
		t.Errorf("applied = %v (b must still run after a failed)", ft.applied)
	}
	for _, want := range []string{"error: api said no", "update ok", "error: boom", "2 failure(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary missing %q:\n%s", want, out)
		}
	}
}

func TestOnlyFiltersAndSkipsUnmanagedCheck(t *testing.T) {
	ft := &fakeTarget{plan: target.Plan{Actions: []target.Action{{Repo: "b", Kind: target.Noop}}}}
	code, _ := run(t, ft, specs("a", "b"), Options{Only: "b"})
	if code != ExitOK {
		t.Fatalf("code = %d", code)
	}
	if len(ft.lastReq.Specs) != 1 || ft.lastReq.Specs[0].Name != "b" || len(ft.lastReq.All) != 2 || ft.lastReq.CheckUnmanaged {
		t.Errorf("request = %+v", ft.lastReq)
	}
}

func TestOnlyUnknownRepoIsUsageError(t *testing.T) {
	code, _ := run(t, &fakeTarget{}, specs("a"), Options{Only: "zzz"})
	if code != ExitUsage {
		t.Fatalf("code = %d", code)
	}
}

func TestPlanFailureFailsEveryRepo(t *testing.T) {
	ft := &fakeTarget{planErr: errors.New("authenticate: 401")}
	code, out := run(t, ft, specs("a", "b"), Options{})
	if code != ExitFailed || strings.Count(out, "error: authenticate: 401") != 2 {
		t.Fatalf("code=%d\n%s", code, out)
	}
}

func TestWarningsAreLoggedButDoNotFailTheRun(t *testing.T) {
	ft := &fakeTarget{
		plan: target.Plan{Actions: []target.Action{
			{Repo: "a", Kind: target.Warn, Err: errors.New("fork mismatch")},
			{Repo: "b", Kind: target.CreateFork},
			{Repo: "c", Kind: target.Update},
		}},
		applyBy: map[string]error{"b": &target.WarningError{Err: errors.New("fork not readable")}},
	}
	code, out := run(t, ft, specs("a", "b", "c"), Options{})
	if code != ExitOK {
		t.Fatalf("code = %d, warnings must not fail the run\n%s", code, out)
	}
	for _, want := range []string{"warning: fork mismatch", "warning: fork not readable", "update ok"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary missing %q:\n%s", want, out)
		}
	}
}
