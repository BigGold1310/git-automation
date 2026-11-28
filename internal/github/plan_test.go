package github

import (
	"strings"
	"testing"

	gh "github.com/google/go-github/v90/github"

	"github.com/BigGold1310/git-automation/internal/config"
	"github.com/BigGold1310/git-automation/internal/target"
)

func spec() config.Repo {
	return config.Repo{
		Name: "app", GitHubOwner: "me", Description: "An app", Visibility: "private",
		DefaultBranch: "main", HasIssues: true, HasWiki: false, DeleteBranchOnMerge: true,
		MergeMethods: []string{config.MergeSquash},
	}
}

// live returns a repository that already matches spec s.
func live(s config.Repo) *gh.Repository {
	return &gh.Repository{
		Name: gh.Ptr(s.Name), Description: gh.Ptr(s.Description), Private: gh.Ptr(s.Visibility == "private"),
		DefaultBranch: gh.Ptr(s.DefaultBranch), HasIssues: gh.Ptr(s.HasIssues), HasWiki: gh.Ptr(s.HasWiki),
		DeleteBranchOnMerge: gh.Ptr(s.DeleteBranchOnMerge),
		AllowMergeCommit:    gh.Ptr(s.AllowsMerge(config.MergeCommit)),
		AllowSquashMerge:    gh.Ptr(s.AllowsMerge(config.MergeSquash)),
		AllowRebaseMerge:    gh.Ptr(s.AllowsMerge(config.MergeRebase)),
	}
}

func TestPlanCreate(t *testing.T) {
	a := planRepo(spec(), nil, planCtx{})
	if a.Kind != target.Create {
		t.Fatalf("kind = %s", a.Kind)
	}
	p := a.Data.(payload)
	if !p.Edit.GetPrivate() || p.Edit.GetAllowSquashMerge() != true || p.Edit.GetAllowMergeCommit() || p.Edit.GetAllowRebaseMerge() {
		t.Errorf("create payload wrong: %+v", p.Edit)
	}
	if p.Edit.DefaultBranch != nil {
		t.Error("default branch must not be sent on create")
	}
	if p.Edit.GetAutoInit() {
		t.Error("auto_init must stay off")
	}
}

func TestPlanNoopWhenMatching(t *testing.T) {
	s := spec()
	a := planRepo(s, live(s), planCtx{})
	if a.Kind != target.Noop || a.Changes() {
		t.Fatalf("want noop, got %s %v", a.Kind, a.Details)
	}
}

func TestPlanUpdateListsOnlyDifferences(t *testing.T) {
	s := spec()
	cur := live(s)
	cur.Description = gh.Ptr("old")
	cur.Private = gh.Ptr(false)
	cur.AllowMergeCommit = gh.Ptr(true) // squash-only wanted
	cur.DefaultBranch = gh.Ptr("master")

	a := planRepo(s, cur, planCtx{BranchExists: true})
	if a.Kind != target.Update {
		t.Fatalf("kind = %s", a.Kind)
	}
	e := a.Data.(payload).Edit
	if e.GetDescription() != "An app" || !e.GetPrivate() || e.GetAllowMergeCommit() || e.GetDefaultBranch() != "main" {
		t.Errorf("edit wrong: %+v", e)
	}
	if e.HasIssues != nil || e.HasWiki != nil || e.AllowSquashMerge != nil || e.DeleteBranchOnMerge != nil {
		t.Errorf("unchanged fields must not be sent: %+v", e)
	}
	if len(a.Details) != 4 {
		t.Errorf("details = %v", a.Details)
	}
}

func TestPlanDefaultBranchDeferredWhenMissing(t *testing.T) {
	s := spec()
	cur := live(s)
	cur.DefaultBranch = gh.Ptr("master")
	a := planRepo(s, cur, planCtx{BranchExists: false})
	if a.Kind != target.Noop {
		t.Fatalf("kind = %s, want noop", a.Kind)
	}
	if len(a.Details) != 1 || !strings.Contains(a.Details[0], "deferred") {
		t.Errorf("details = %v", a.Details)
	}
}

func TestPlanDeferredNoteAlongsideUpdate(t *testing.T) {
	s := spec()
	cur := live(s)
	cur.DefaultBranch = gh.Ptr("master")
	cur.HasWiki = gh.Ptr(true)
	a := planRepo(s, cur, planCtx{BranchExists: false})
	if a.Kind != target.Update {
		t.Fatalf("kind = %s", a.Kind)
	}
	if a.Data.(payload).Edit.DefaultBranch != nil {
		t.Error("default branch must not be sent while the branch is missing")
	}
	if !strings.Contains(strings.Join(a.Details, "|"), "deferred") {
		t.Errorf("details = %v", a.Details)
	}
}

func TestPlanForks(t *testing.T) {
	fs := spec()
	fs.ForkOf = "up/stream"
	fs.Visibility = "public"

	t.Run("create fork", func(t *testing.T) {
		if a := planRepo(fs, nil, planCtx{}); a.Kind != target.CreateFork {
			t.Fatalf("kind = %s (%v)", a.Kind, a.Err)
		}
	})
	t.Run("private fork on personal account fails", func(t *testing.T) {
		ps := fs
		ps.Visibility = "private"
		a := planRepo(ps, nil, planCtx{OwnerIsOrg: false})
		if a.Kind != target.Failed || !strings.Contains(a.Err.Error(), "cannot be private") {
			t.Fatalf("got %s %v", a.Kind, a.Err)
		}
	})
	t.Run("private fork in org is allowed", func(t *testing.T) {
		ps := fs
		ps.Visibility = "private"
		if a := planRepo(ps, nil, planCtx{OwnerIsOrg: true}); a.Kind != target.CreateFork {
			t.Fatalf("kind = %s (%v)", a.Kind, a.Err)
		}
	})
	t.Run("existing correct fork is managed like any repo", func(t *testing.T) {
		cur := live(fs)
		cur.Fork = gh.Ptr(true)
		cur.Parent = &gh.Repository{FullName: gh.Ptr("UP/stream")} // case-insensitive
		if a := planRepo(fs, cur, planCtx{}); a.Kind != target.Noop {
			t.Fatalf("kind = %s (%v)", a.Kind, a.Err)
		}
	})
	t.Run("wrong parent", func(t *testing.T) {
		cur := live(fs)
		cur.Fork = gh.Ptr(true)
		cur.Parent = &gh.Repository{FullName: gh.Ptr("other/stream")}
		a := planRepo(fs, cur, planCtx{})
		if a.Kind != target.Failed || !strings.Contains(a.Err.Error(), "other/stream") {
			t.Fatalf("got %s %v", a.Kind, a.Err)
		}
	})
	t.Run("exists but not a fork", func(t *testing.T) {
		a := planRepo(fs, live(fs), planCtx{})
		if a.Kind != target.Failed || !strings.Contains(a.Err.Error(), "not a fork") {
			t.Fatalf("got %s %v", a.Kind, a.Err)
		}
	})
}
