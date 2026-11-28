package config

import (
	"errors"
	"strings"
	"testing"
)

func parse(t *testing.T, y string) ([]Repo, error) {
	t.Helper()
	return Parse(strings.NewReader(y))
}

func TestParseMergesDefaultsAndOverrides(t *testing.T) {
	repos, err := parse(t, `
defaults:
  github_owner: me
  visibility: private
  default_branch: main
  has_issues: true
  has_wiki: false
  delete_branch_on_merge: true
  merge_methods: [squash]
repos:
  my-lib:
    description: "A lib"
    visibility: public
    has_issues: false
    merge_methods: [squash, rebase, squash]
  my-app:
    description: "An app"
  empty-entry:
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 3 {
		t.Fatalf("want 3 repos, got %d", len(repos))
	}
	// sorted by name
	if repos[0].Name != "empty-entry" || repos[1].Name != "my-app" || repos[2].Name != "my-lib" {
		t.Fatalf("unexpected order: %v %v %v", repos[0].Name, repos[1].Name, repos[2].Name)
	}
	lib := repos[2]
	if lib.Visibility != "public" || lib.HasIssues || lib.GitHubOwner != "me" || lib.Description != "A lib" {
		t.Errorf("override not applied: %+v", lib)
	}
	if got := strings.Join(lib.MergeMethods, ","); got != "squash,rebase" {
		t.Errorf("merge methods = %q (want de-duplicated squash,rebase)", got)
	}
	app := repos[1]
	if app.Visibility != "private" || !app.HasIssues || app.HasWiki || !app.DeleteBranchOnMerge || app.DefaultBranch != "main" {
		t.Errorf("defaults not applied: %+v", app)
	}
	if !app.AllowsMerge(MergeSquash) || app.AllowsMerge(MergeCommit) {
		t.Errorf("merge methods wrong: %v", app.MergeMethods)
	}
}

func TestBuiltInFallbacks(t *testing.T) {
	repos, err := parse(t, "defaults: {github_owner: me}\nrepos: {a: {}}\n")
	if err != nil {
		t.Fatal(err)
	}
	r := repos[0]
	if r.Visibility != "private" || r.DefaultBranch != "main" || !r.HasIssues || r.HasWiki || !r.DeleteBranchOnMerge {
		t.Errorf("fallbacks wrong: %+v", r)
	}
	if len(r.MergeMethods) != 1 || r.MergeMethods[0] != MergeSquash {
		t.Errorf("default merge methods = %v", r.MergeMethods)
	}
}

func TestForkOf(t *testing.T) {
	repos, err := parse(t, "defaults: {github_owner: me}\nrepos:\n  f: {fork_of: up/stream}\n")
	if err != nil {
		t.Fatal(err)
	}
	if !repos[0].IsFork() || repos[0].ForkOf != "up/stream" {
		t.Errorf("fork not parsed: %+v", repos[0])
	}
}

func TestValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want []string
	}{
		{"missing owner", "repos: {a: {}}", []string{"repos.a.github_owner: required"}},
		{"bad visibility", "defaults: {github_owner: me}\nrepos: {a: {visibility: secret}}", []string{`repos.a.visibility: must be "private" or "public"`}},
		{"bad repo name", "defaults: {github_owner: me}\nrepos: {'a b': {}}", []string{"repos.a b: invalid repository name"}},
		{"bad fork_of", "defaults: {github_owner: me}\nrepos: {a: {fork_of: nope}}", []string{"repos.a.fork_of: must look like"}},
		{"self fork", "defaults: {github_owner: me}\nrepos: {a: {fork_of: me/a}}", []string{"fork of itself"}},
		{"fork_of in defaults", "defaults: {github_owner: me, fork_of: a/b}\nrepos: {a: {}}", []string{"defaults.fork_of"}},
		{"bad merge method", "defaults: {github_owner: me}\nrepos: {a: {merge_methods: [ff]}}", []string{`repos.a.merge_methods: unknown method "ff"`}},
		{"empty merge methods", "defaults: {github_owner: me}\nrepos: {a: {merge_methods: []}}", []string{"at least one merge method"}},
		{"no repos", "defaults: {github_owner: me}\nrepos: {}", []string{"repos: at least one"}},
		{"unknown key", "defaults: {github_owner: me}\nrepos: {a: {gitlab_group: x}}", []string{"gitlab_group"}},
		{"wrong type", "defaults: {github_owner: me}\nrepos: {a: {has_issues: maybe}}", []string{"yaml:"}},
		{"empty file", "", []string{"empty"}},
		{"bad branch", "defaults: {github_owner: me}\nrepos: {a: {default_branch: 'a b'}}", []string{"repos.a.default_branch"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse(t, tc.yaml)
			if err == nil {
				t.Fatal("expected an error")
			}
			var errs Errors
			if !errors.As(err, &errs) {
				t.Fatalf("expected config.Errors, got %T", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err.Error(), w)
				}
			}
		})
	}
}

func TestAllErrorsReportedTogether(t *testing.T) {
	_, err := parse(t, "repos:\n  a: {visibility: x}\n  b: {merge_methods: [zz]}\n")
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("want Errors, got %v", err)
	}
	// a: owner + visibility, b: owner + merge method
	if len(errs) != 4 {
		t.Errorf("want 4 problems, got %d: %v", len(errs), errs)
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load("/definitely/not/here.yaml"); err == nil {
		t.Fatal("expected error")
	}
}
