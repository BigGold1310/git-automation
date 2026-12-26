package github

import (
	"fmt"
	"strings"

	gh "github.com/google/go-github/v90/github"

	"github.com/BigGold1310/git-automation/internal/config"
	"github.com/BigGold1310/git-automation/internal/target"
)

// planCtx is what planning needs to know beyond the spec and the live repo.
type planCtx struct {
	OwnerIsOrg   bool
	BranchExists bool                  // the configured default branch exists on the live repo
	Ruleset      *gh.RepositoryRuleset // the tool's ruleset, nil if absent
	// NoRulesets is set when GitHub does not offer rulesets for this repository.
	NoRulesets bool
}

// payload travels from Plan to Apply inside target.Action.Data.
type payload struct {
	Spec       config.Repo
	OwnerIsOrg bool
	Edit       *gh.Repository // fields to send; nil when nothing to send
	SetRuleset bool           // create or update the force push ruleset
	RulesetID  int64          // ruleset to update; 0 creates one
}

// planRepo is pure: it compares the desired spec with the live repository
// (nil when it does not exist) and returns the action to take.
func planRepo(spec config.Repo, cur *gh.Repository, pc planCtx) target.Action {
	a := target.Action{Repo: spec.Name}
	if cur == nil {
		return planMissing(a, spec, pc)
	}
	if spec.IsFork() {
		if !cur.GetFork() {
			return warned(a, "exists but is not a fork (expected fork of %s)", spec.ForkOf)
		}
		if parent := cur.GetParent().GetFullName(); !strings.EqualFold(parent, spec.ForkOf) {
			return warned(a, "is a fork of %q, config expects %q", parent, spec.ForkOf)
		}
	}
	edit, details := diff(spec, cur, pc.BranchExists)
	data := payload{Spec: spec, OwnerIsOrg: pc.OwnerIsOrg, Edit: edit}
	notes := deferredNote(spec, cur, pc)
	switch {
	case !spec.BlockForcePush:
	case pc.NoRulesets:
		notes = append(notes, "block_force_push skipped: private repositories need a paid GitHub plan")
	case pc.Ruleset == nil || !rulesetMatches(spec, pc.Ruleset):
		data.SetRuleset, data.RulesetID = true, pc.Ruleset.GetID()
		details = append(details, "block force push on "+protectedRef(spec))
	}
	if len(details) == 0 {
		a.Kind = target.Noop
		a.Details = notes
		return a
	}
	a.Kind = target.Update
	a.Details = append(details, notes...)
	a.Data = data
	return a
}

func planMissing(a target.Action, spec config.Repo, pc planCtx) target.Action {
	if spec.IsFork() {
		a.Kind = target.CreateFork
		a.Details = []string{"fork of " + spec.ForkOf, "then apply settings"}
		a.Data = payload{Spec: spec, OwnerIsOrg: pc.OwnerIsOrg, SetRuleset: spec.BlockForcePush}
		return a
	}
	a.Kind = target.Create
	a.Details = []string{
		fmt.Sprintf("visibility: %s", spec.Visibility),
		fmt.Sprintf("merge methods: %s", strings.Join(spec.MergeMethods, ",")),
		fmt.Sprintf("default branch %q takes effect with the first push", spec.DefaultBranch),
	}
	if spec.BlockForcePush {
		a.Details = append(a.Details, "block force push on "+protectedRef(spec))
	}
	a.Data = payload{Spec: spec, OwnerIsOrg: pc.OwnerIsOrg, Edit: desired(spec), SetRuleset: spec.BlockForcePush}
	return a
}

func failed(a target.Action, format string, args ...any) target.Action {
	a.Kind = target.Failed
	a.Err = fmt.Errorf(format, args...)
	return a
}

// warned is failed for problems that are only logged: fork mismatches. They
// need a decision by the owner and retrying cannot fix them, so they must not
// fail the whole run.
func warned(a target.Action, format string, args ...any) target.Action {
	a.Kind = target.Warn
	a.Err = fmt.Errorf(format, args...)
	return a
}

// desired returns the settings Create sends. Default branch is excluded: an
// empty repository takes its default branch from the first push.
func desired(spec config.Repo) *gh.Repository {
	return &gh.Repository{
		Name:                gh.Ptr(spec.Name),
		Description:         gh.Ptr(spec.Description),
		Private:             gh.Ptr(spec.Visibility == "private"),
		HasIssues:           gh.Ptr(spec.HasIssues),
		HasWiki:             gh.Ptr(spec.HasWiki),
		DeleteBranchOnMerge: gh.Ptr(spec.DeleteBranchOnMerge),
		AllowMergeCommit:    gh.Ptr(spec.AllowsMerge(config.MergeCommit)),
		AllowSquashMerge:    gh.Ptr(spec.AllowsMerge(config.MergeSquash)),
		AllowRebaseMerge:    gh.Ptr(spec.AllowsMerge(config.MergeRebase)),
		AutoInit:            gh.Ptr(false),
	}
}

// diff returns an Edit holding only differing fields and a description of each.
func diff(spec config.Repo, cur *gh.Repository, branchExists bool) (*gh.Repository, []string) {
	edit := &gh.Repository{}
	var details []string
	change := func(field string, from, to any) {
		details = append(details, fmt.Sprintf("%s: %v -> %v", field, from, to))
	}

	if cur.GetDescription() != spec.Description {
		edit.Description = gh.Ptr(spec.Description)
		change("description", quote(cur.GetDescription()), quote(spec.Description))
	}
	// Forks have no configured visibility or default branch: both are inherited.
	if wantPrivate := spec.Visibility == "private"; spec.Visibility != "" && cur.GetPrivate() != wantPrivate {
		edit.Private = gh.Ptr(wantPrivate)
		change("visibility", visibility(cur.GetPrivate()), spec.Visibility)
	}
	if spec.DefaultBranch != "" && cur.GetDefaultBranch() != spec.DefaultBranch && branchExists {
		edit.DefaultBranch = gh.Ptr(spec.DefaultBranch)
		change("default_branch", cur.GetDefaultBranch(), spec.DefaultBranch)
	}
	if cur.GetHasIssues() != spec.HasIssues {
		edit.HasIssues = gh.Ptr(spec.HasIssues)
		change("has_issues", cur.GetHasIssues(), spec.HasIssues)
	}
	if cur.GetHasWiki() != spec.HasWiki {
		edit.HasWiki = gh.Ptr(spec.HasWiki)
		change("has_wiki", cur.GetHasWiki(), spec.HasWiki)
	}
	if cur.GetDeleteBranchOnMerge() != spec.DeleteBranchOnMerge {
		edit.DeleteBranchOnMerge = gh.Ptr(spec.DeleteBranchOnMerge)
		change("delete_branch_on_merge", cur.GetDeleteBranchOnMerge(), spec.DeleteBranchOnMerge)
	}
	if want := spec.AllowsMerge(config.MergeCommit); cur.GetAllowMergeCommit() != want {
		edit.AllowMergeCommit = gh.Ptr(want)
		change("allow_merge_commit", cur.GetAllowMergeCommit(), want)
	}
	if want := spec.AllowsMerge(config.MergeSquash); cur.GetAllowSquashMerge() != want {
		edit.AllowSquashMerge = gh.Ptr(want)
		change("allow_squash_merge", cur.GetAllowSquashMerge(), want)
	}
	if want := spec.AllowsMerge(config.MergeRebase); cur.GetAllowRebaseMerge() != want {
		edit.AllowRebaseMerge = gh.Ptr(want)
		change("allow_rebase_merge", cur.GetAllowRebaseMerge(), want)
	}
	if len(details) == 0 {
		return nil, nil
	}
	return edit, details
}

// deferredNote explains a default branch that cannot be switched yet.
func deferredNote(spec config.Repo, cur *gh.Repository, pc planCtx) []string {
	if spec.DefaultBranch != "" && cur.GetDefaultBranch() != spec.DefaultBranch && !pc.BranchExists {
		return []string{fmt.Sprintf("default_branch %q deferred: branch does not exist yet", spec.DefaultBranch)}
	}
	return nil
}

func visibility(private bool) string {
	if private {
		return "private"
	}
	return "public"
}

func quote(s string) string { return fmt.Sprintf("%q", s) }
