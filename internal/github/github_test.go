package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gh "github.com/google/go-github/v90/github"

	"github.com/BigGold1310/git-automation/internal/config"
	"github.com/BigGold1310/git-automation/internal/target"
)

// fakeGitHub is a tiny in-memory GitHub API.
type fakeGitHub struct {
	mu                sync.Mutex
	repos             []map[string]any // listed + readable repositories
	branches          map[string]bool  // "repo/branch" -> exists
	calls             []string
	bodies            map[string]string // "METHOD path" -> last body
	pageSize          int
	rulesetsForbidden bool
	forkGets          int    // GET of a forked repo returns 404 this many times first
	forkName          string // full_name the fork request answers with ("" = empty body)
	appToken          bool   // behave like an installation token: no GET /user, no GET /user/repos
	srv               *httptest.Server
}

func newFake(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{branches: map[string]bool{}, bodies: map[string]string{}, pageSize: 2}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "GET ") {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeGitHub) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.Method + " " + r.URL.Path
	f.calls = append(f.calls, key)
	body, _ := io.ReadAll(r.Body)
	f.bodies[key] = string(body)
	w.Header().Set("Content-Type", "application/json")
	reply := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")

	switch {
	case f.appToken && (key == "GET /user" || key == "GET /user/repos"):
		reply(403, map[string]any{"message": "Resource not accessible by integration"})
	case key == "GET /user":
		reply(200, map[string]any{"login": "me", "type": "User"})
	case key == "GET /users/me":
		reply(200, map[string]any{"login": "me", "type": "User"})
	case key == "GET /users/acme":
		reply(200, map[string]any{"login": "acme", "type": "Organization"})
	case key == "GET /users/stranger":
		reply(200, map[string]any{"login": "stranger", "type": "User"})
	case key == "GET /user/repos" || key == "GET /orgs/acme/repos":
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		page = max(page, 1)
		lo, hi := (page-1)*f.pageSize, min(page*f.pageSize, len(f.repos))
		if hi < len(f.repos) {
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=%d>; rel="next"`, f.srv.URL, r.URL.Path, page+1))
		}
		reply(200, f.repos[lo:hi])
	case r.Method == "GET" && len(p) == 4 && p[3] == "rulesets":
		if f.rulesetsForbidden {
			reply(403, map[string]any{"message": "Upgrade to GitHub Pro or make this repository public to enable this feature."})
			return
		}
		reply(200, []any{})
	case r.Method == "POST" && len(p) == 4 && p[3] == "rulesets":
		reply(201, map[string]any{"id": 1})
	case r.Method == "GET" && len(p) == 3 && p[0] == "repos":
		if f.forkGets > 0 {
			f.forkGets--
			reply(404, map[string]any{"message": "Not Found"})
			return
		}
		for _, repo := range f.repos {
			if repo["name"] == p[2] {
				reply(200, repo)
				return
			}
		}
		reply(404, map[string]any{"message": "Not Found"})
	case r.Method == "GET" && len(p) == 5 && p[3] == "branches":
		if f.branches[p[2]+"/"+p[4]] {
			reply(200, map[string]any{"name": p[4]})
			return
		}
		reply(404, map[string]any{"message": "Branch not found"})
	case key == "POST /user/repos":
		reply(201, map[string]any{"name": "created"})
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/forks"):
		if f.forkName != "" {
			reply(202, map[string]any{"full_name": f.forkName})
			return
		}
		reply(202, map[string]any{})
	case r.Method == "PATCH":
		reply(200, map[string]any{"name": p[2]})
	default:
		reply(500, map[string]any{"message": "unexpected " + key})
	}
}

func (f *fakeGitHub) target(t *testing.T) *Target {
	t.Helper()
	client, err := NewClient("ghp_supersecret", f.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	tg := New(client, slog.New(slog.NewTextHandler(io.Discard, nil)))
	tg.sleep = func(time.Duration) {}
	return tg
}

func repoJSON(name, desc string, extra map[string]any) map[string]any {
	m := map[string]any{
		"name": name, "description": desc, "private": true, "default_branch": "main",
		"has_issues": true, "has_wiki": false, "delete_branch_on_merge": true,
		"allow_merge_commit": false, "allow_squash_merge": true, "allow_rebase_merge": false,
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func s(name, desc string) config.Repo {
	r := spec()
	r.Name, r.Description = name, desc
	return r
}

func TestPlanReadsOnlyAndClassifies(t *testing.T) {
	f := newFake(t)
	f.repos = []map[string]any{
		repoJSON("same", "S", nil),
		repoJSON("changed", "old description", nil),
		repoJSON("extra", "not in config", nil),
		repoJSON("archived-extra", "x", map[string]any{"archived": true}),
		repoJSON("also-extra", "x", nil),
	} // 5 repos, page size 2 -> exercises pagination
	f.branches["same/main"] = true
	specs := []config.Repo{s("same", "S"), s("changed", "new description"), s("brand-new", "N")}

	plan, err := f.target(t).Plan(context.Background(), target.PlanRequest{Specs: specs, All: specs, CheckUnmanaged: true})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]target.Kind{}
	for _, a := range plan.Actions {
		got[a.Repo] = a.Kind
	}
	want := map[string]target.Kind{"same": target.Noop, "changed": target.Update, "brand-new": target.Create}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %s want %s", k, got[k], v)
		}
	}
	if len(plan.Warnings) != 2 ||
		plan.Warnings[0] != "github: not managed: me/also-extra" || plan.Warnings[1] != "github: not managed: me/extra" {
		t.Errorf("warnings = %v (archived repos must be ignored)", plan.Warnings)
	}
	if w := f.writes(); len(w) != 0 {
		t.Errorf("planning must not write, got %v", w)
	}
}

func TestOnlySkipsUnmanagedCheck(t *testing.T) {
	f := newFake(t)
	f.repos = []map[string]any{repoJSON("a", "A", nil), repoJSON("other", "o", nil)}
	f.branches["a/main"] = true
	specs := []config.Repo{s("a", "A")}
	plan, err := f.target(t).Plan(context.Background(), target.PlanRequest{Specs: specs, All: specs})
	if err != nil || len(plan.Warnings) != 0 {
		t.Fatalf("err=%v warnings=%v", err, plan.Warnings)
	}
}

func TestApplyCreateAndUpdate(t *testing.T) {
	f := newFake(t)
	f.repos = []map[string]any{repoJSON("changed", "old", nil)}
	f.branches["changed/main"] = true
	specs := []config.Repo{s("changed", "new"), s("brand-new", "N")}
	tg := f.target(t)

	plan, err := tg.Plan(context.Background(), target.PlanRequest{Specs: specs, All: specs})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range plan.Actions {
		if err := tg.Apply(context.Background(), a); err != nil {
			t.Fatalf("apply %s: %v", a.Repo, err)
		}
	}
	patch := f.bodies["PATCH /repos/me/changed"]
	if !strings.Contains(patch, `"description":"new"`) || strings.Contains(patch, "has_wiki") {
		t.Errorf("PATCH body should carry only the changed field: %s", patch)
	}
	create := f.bodies["POST /user/repos"]
	for _, frag := range []string{`"name":"brand-new"`, `"private":true`, `"allow_squash_merge":true`, `"allow_merge_commit":false`, `"delete_branch_on_merge":true`} {
		if !strings.Contains(create, frag) {
			t.Errorf("create body missing %s: %s", frag, create)
		}
	}
}

func TestSecondRunIsIdempotent(t *testing.T) {
	f := newFake(t)
	f.repos = []map[string]any{repoJSON("a", "A", nil)}
	f.branches["a/main"] = true
	specs := []config.Repo{s("a", "A")}
	for i := 0; i < 2; i++ {
		plan, err := f.target(t).Plan(context.Background(), target.PlanRequest{Specs: specs, All: specs})
		if err != nil || plan.Actions[0].Kind != target.Noop {
			t.Fatalf("run %d: err=%v action=%+v", i, err, plan.Actions)
		}
	}
}

func TestForkCreationWaitsThenAppliesSettings(t *testing.T) {
	f := newFake(t)
	f.forkGets = 2 // fork not readable for the first two polls
	fs := s("my-fork", "Forked")
	fs.ForkOf = "up/stream"
	fs.Visibility, fs.DefaultBranch = "", ""
	tg := f.target(t)

	plan, err := tg.Plan(context.Background(), target.PlanRequest{Specs: []config.Repo{fs}, All: []config.Repo{fs}})
	if err != nil || plan.Actions[0].Kind != target.CreateFork {
		t.Fatalf("plan: err=%v actions=%+v", err, plan.Actions)
	}
	// The fork becomes readable (public, wrong description) once polling succeeds.
	f.repos = []map[string]any{repoJSON("my-fork", "upstream description", map[string]any{"private": false, "default_branch": "master", "fork": true})}
	f.branches["my-fork/main"] = true

	if err := tg.Apply(context.Background(), plan.Actions[0]); err != nil {
		t.Fatal(err)
	}
	if got := f.bodies["POST /repos/up/stream/forks"]; !strings.Contains(got, `"name":"my-fork"`) {
		t.Errorf("fork body = %s", got)
	}
	patch := f.bodies["PATCH /repos/me/my-fork"]
	if !strings.Contains(patch, `"description":"Forked"`) || strings.Contains(patch, "default_branch") || strings.Contains(patch, `"private"`) {
		t.Errorf("settings not applied to fork: %s", patch)
	}
}

func TestForkTimesOut(t *testing.T) {
	f := newFake(t)
	f.forkGets = 1000
	fs := s("my-fork", "x")
	fs.ForkOf = "up/stream"
	fs.Visibility = "public"
	tg := f.target(t)
	tg.forkPolls = 3
	err := tg.Apply(context.Background(), target.Action{Repo: "my-fork", Kind: target.CreateFork, Data: payload{Spec: fs}})
	var w *target.WarningError
	if !errors.As(err, &w) || !strings.Contains(err.Error(), "not readable") {
		t.Fatalf("err = %v", err)
	}
}

func TestOrganizationOwnerUsesOrgEndpoints(t *testing.T) {
	f := newFake(t)
	f.repos = []map[string]any{repoJSON("a", "A", nil)}
	f.branches["a/main"] = true
	sp := s("a", "A")
	sp.GitHubOwner = "acme"
	plan, err := f.target(t).Plan(context.Background(), target.PlanRequest{Specs: []config.Repo{sp}, All: []config.Repo{sp}})
	if err != nil || plan.Actions[0].Kind != target.Noop {
		t.Fatalf("err=%v actions=%+v", err, plan.Actions)
	}
	if plan.Actions[0].Changes() {
		t.Error("noop must not change anything")
	}
}

func TestAnotherUsersAccountIsRefused(t *testing.T) {
	f := newFake(t)
	sp := s("a", "A")
	sp.GitHubOwner = "stranger"
	plan, err := f.target(t).Plan(context.Background(), target.PlanRequest{Specs: []config.Repo{sp}, All: []config.Repo{sp}})
	if err != nil {
		t.Fatal(err)
	}
	if a := plan.Actions[0]; a.Kind != target.Failed || !strings.Contains(a.Err.Error(), "another user") {
		t.Fatalf("got %s %v", a.Kind, a.Err)
	}
}

func TestAuthFailureAbortsPlan(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
	}))
	defer srv.Close()
	client, _ := NewClient("tok_abcdef", srv.URL)
	tg := New(client, slog.New(slog.NewTextHandler(io.Discard, nil)))
	_, err := tg.Plan(context.Background(), target.PlanRequest{Specs: []config.Repo{spec()}, All: []config.Repo{spec()}})
	if err == nil || !strings.Contains(err.Error(), "authenticate") {
		t.Fatalf("err = %v", err)
	}
}

func TestAppTokenPersonalAccountReadsReposOneByOne(t *testing.T) {
	f := newFake(t)
	f.appToken = true
	f.repos = []map[string]any{repoJSON("same", "S", nil), repoJSON("changed", "old", nil), repoJSON("extra", "x", nil)}
	f.branches["same/main"] = true
	f.branches["changed/main"] = true
	specs := []config.Repo{s("same", "S"), s("changed", "new"), s("brand-new", "N")}
	tg := f.target(t)

	plan, err := tg.Plan(context.Background(), target.PlanRequest{Specs: specs, All: specs, CheckUnmanaged: true})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]target.Kind{}
	for _, a := range plan.Actions {
		got[a.Repo] = a.Kind
	}
	want := map[string]target.Kind{"same": target.Noop, "changed": target.Update, "brand-new": target.Create}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %s want %s", k, got[k], v)
		}
	}
	if len(plan.Warnings) != 0 {
		t.Errorf("no unmanaged check without a listing, got %v", plan.Warnings)
	}
	for _, c := range f.calls {
		if c == "GET /user/repos" {
			t.Error("must not list /user/repos with an installation token")
		}
	}
	for _, a := range plan.Actions {
		if !a.Changes() {
			continue
		}
		if err := tg.Apply(context.Background(), a); err != nil {
			t.Fatalf("apply %s: %v", a.Repo, err)
		}
	}
	if !strings.Contains(f.bodies["POST /user/repos"], `"name":"brand-new"`) {
		t.Errorf("create body = %s", f.bodies["POST /user/repos"])
	}
}

func TestAppTokenOrganizationStillLists(t *testing.T) {
	f := newFake(t)
	f.appToken = true
	f.repos = []map[string]any{repoJSON("a", "A", nil), repoJSON("other", "o", nil)}
	f.branches["a/main"] = true
	sp := s("a", "A")
	sp.GitHubOwner = "acme"
	plan, err := f.target(t).Plan(context.Background(), target.PlanRequest{Specs: []config.Repo{sp}, All: []config.Repo{sp}, CheckUnmanaged: true})
	if err != nil || plan.Actions[0].Kind != target.Noop {
		t.Fatalf("err=%v actions=%+v", err, plan.Actions)
	}
	if len(plan.Warnings) != 1 || plan.Warnings[0] != "github: not managed: acme/other" {
		t.Errorf("warnings = %v", plan.Warnings)
	}
}

func TestForkAnsweredWithDifferentNameIsReported(t *testing.T) {
	f := newFake(t)
	f.forkName = "me/cli"
	fs := s("my-fork", "x")
	fs.ForkOf = "up/cli"
	fs.Visibility = "public"
	err := f.target(t).Apply(context.Background(), target.Action{Repo: "my-fork", Kind: target.CreateFork, Data: payload{Spec: fs}})
	var w *target.WarningError
	if !errors.As(err, &w) || !strings.Contains(err.Error(), "me/cli, not me/my-fork") {
		t.Fatalf("err = %v", err)
	}
}

func TestBlockForcePushIsCreatedOnce(t *testing.T) {
	spec := s("app", "An app")
	spec.BlockForcePush = true
	a := planRepo(spec, live(spec), planCtx{})
	if p, ok := a.Data.(payload); !ok || !p.SetRuleset || p.RulesetID != 0 || p.Edit != nil {
		t.Fatalf("want ruleset create only, got %s %+v", a.Kind, a.Data)
	}

	rs := desiredRuleset(spec)
	rs.ID = gh.Ptr(int64(7))
	if a := planRepo(spec, live(spec), planCtx{Ruleset: &rs}); a.Kind != target.Noop {
		t.Fatalf("want noop, got %s %v", a.Kind, a.Details)
	}

	rs.Enforcement = gh.RulesetEnforcementDisabled
	a = planRepo(spec, live(spec), planCtx{Ruleset: &rs})
	if p, ok := a.Data.(payload); !ok || p.RulesetID != 7 {
		t.Fatalf("want update of ruleset 7, got %s %+v", a.Kind, a.Data)
	}
}

func TestForcePushRulesetPlanAndApply(t *testing.T) {
	for _, forbidden := range []bool{false, true} {
		f := newFake(t)
		f.rulesetsForbidden = forbidden
		f.repos = []map[string]any{repoJSON("app", "An app", nil)}
		spec := s("app", "An app")
		spec.BlockForcePush = true
		tg := f.target(t)

		plan, err := tg.Plan(context.Background(), target.PlanRequest{Specs: []config.Repo{spec}, All: []config.Repo{spec}})
		if err != nil {
			t.Fatal(err)
		}
		a := plan.Actions[0]
		if forbidden {
			if a.Kind != target.Noop {
				t.Fatalf("free private repo: want noop, got %s %v", a.Kind, a.Err)
			}
			continue
		}
		if err := tg.Apply(context.Background(), a); err != nil {
			t.Fatal(err)
		}
		if w := f.writes(); len(w) != 1 || w[0] != "POST /repos/me/app/rulesets" {
			t.Fatalf("writes = %v", w)
		}
		body := f.bodies["POST /repos/me/app/rulesets"]
		for _, frag := range []string{`"non_fast_forward"`, `"refs/heads/main"`, `"enforcement":"active"`} {
			if !strings.Contains(body, frag) {
				t.Errorf("ruleset body missing %s: %s", frag, body)
			}
		}
	}
}
