// Package config loads and validates repos.yaml.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Merge methods accepted in merge_methods.
const (
	MergeCommit = "merge"
	MergeSquash = "squash"
	MergeRebase = "rebase"
)

var (
	repoNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	ownerRe    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?$`)
	forkOfRe   = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?/[A-Za-z0-9._-]+$`)
)

// Repo is the fully merged desired state of one repository.
type Repo struct {
	Name                string
	Description         string
	GitHubOwner         string
	Visibility          string // "private" or "public"; empty for forks (inherited)
	DefaultBranch       string // empty for forks (inherited)
	HasIssues           bool
	HasWiki             bool
	DeleteBranchOnMerge bool
	MergeMethods        []string // subset of merge, squash, rebase
	BlockForcePush      bool     // forbid force pushes to the default branch
	ForkOf              string   // "owner/repo" of the upstream, empty if not a fork
}

// IsFork reports whether the repository is a fork of an upstream.
func (r Repo) IsFork() bool { return r.ForkOf != "" }

// AllowsMerge reports whether the given merge method is enabled.
func (r Repo) AllowsMerge(method string) bool {
	for _, m := range r.MergeMethods {
		if m == method {
			return true
		}
	}
	return false
}

// Errors aggregates all validation problems found in a config file.
type Errors []string

func (e Errors) Error() string {
	return fmt.Sprintf("invalid config (%d problem(s)):\n  - %s", len(e), strings.Join(e, "\n  - "))
}

// common holds the settings shared by repository and fork defaults and entries.
// Pointers distinguish "unset" from zero values.
type common struct {
	HasIssues           *bool    `yaml:"has_issues"`
	HasWiki             *bool    `yaml:"has_wiki"`
	DeleteBranchOnMerge *bool    `yaml:"delete_branch_on_merge"`
	MergeMethods        []string `yaml:"merge_methods"`
	BlockForcePush      *bool    `yaml:"block_force_push"`
}

// repoDefaults apply to normal repositories.
type repoDefaults struct {
	Visibility    *string `yaml:"visibility"`
	DefaultBranch *string `yaml:"default_branch"`
	common        `yaml:",inline"`
}

// forkDefaults apply to forks. Visibility and default branch are not here:
// a fork inherits both from its upstream.
type forkDefaults struct {
	common `yaml:",inline"`
}

// entry is one item under repos.
type entry struct {
	Description   *string `yaml:"description"`
	Visibility    *string `yaml:"visibility"`
	DefaultBranch *string `yaml:"default_branch"`
	ForkOf        *string `yaml:"fork_of"`
	common        `yaml:",inline"`
}

type file struct {
	GitHubOwner  string           `yaml:"github_owner"`
	Defaults     repoDefaults     `yaml:"defaults"`
	ForkDefaults forkDefaults     `yaml:"fork_defaults"`
	Repos        map[string]entry `yaml:"repos"`
}

// Load reads and validates the config file at path.
func Load(path string) ([]Repo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open config: %w", err)
	}
	defer f.Close()
	return Parse(f)
}

// Parse reads and validates a config from r. Unknown keys are rejected.
func Parse(r io.Reader) ([]Repo, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var cfg file
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, Errors{"config file is empty"}
		}
		return nil, Errors{fmt.Sprintf("yaml: %v", err)}
	}
	return build(cfg)
}

func build(cfg file) ([]Repo, error) {
	var errs Errors
	switch {
	case cfg.GitHubOwner == "":
		errs = append(errs, "github_owner: required")
	case !ownerRe.MatchString(cfg.GitHubOwner):
		errs = append(errs, fmt.Sprintf("github_owner: invalid owner %q", cfg.GitHubOwner))
	}
	if len(cfg.Repos) == 0 {
		errs = append(errs, "repos: at least one repository is required")
	}

	names := make([]string, 0, len(cfg.Repos))
	for name := range cfg.Repos {
		names = append(names, name)
	}
	sort.Strings(names)

	repos := make([]Repo, 0, len(names))
	for _, name := range names {
		repo, problems := merge(name, cfg, cfg.Repos[name])
		errs = append(errs, problems...)
		repos = append(repos, repo)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return repos, nil
}

// merge builds one Repo. Forks take their settings from fork_defaults and
// normal repositories from defaults; the two tables are never mixed.
func merge(name string, cfg file, e entry) (Repo, []string) {
	p := "repos." + name
	var errs []string
	add := func(field, msg string) { errs = append(errs, fmt.Sprintf("%s.%s: %s", p, field, msg)) }

	if !repoNameRe.MatchString(name) || name == "." || name == ".." {
		errs = append(errs, fmt.Sprintf("%s: invalid repository name (allowed: letters, digits, '.', '_', '-')", p))
	}

	r := Repo{
		Name:        name,
		GitHubOwner: cfg.GitHubOwner,
		Description: strOr(e.Description, nil, ""),
		ForkOf:      strOr(e.ForkOf, nil, ""),
	}

	base := cfg.Defaults.common
	if r.IsFork() {
		base = cfg.ForkDefaults.common
		if !forkOfRe.MatchString(r.ForkOf) {
			add("fork_of", fmt.Sprintf("must look like \"owner/repo\", got %q", r.ForkOf))
		} else if strings.EqualFold(r.ForkOf, r.GitHubOwner+"/"+name) {
			add("fork_of", "a repository cannot be a fork of itself")
		}
		if e.Visibility != nil {
			add("visibility", "not allowed on a fork: it is inherited from the upstream")
		}
		if e.DefaultBranch != nil {
			add("default_branch", "not allowed on a fork: it is inherited from the upstream")
		}
	} else {
		r.Visibility = strOr(e.Visibility, cfg.Defaults.Visibility, "private")
		r.DefaultBranch = strOr(e.DefaultBranch, cfg.Defaults.DefaultBranch, "main")
		if r.Visibility != "private" && r.Visibility != "public" {
			add("visibility", fmt.Sprintf("must be \"private\" or \"public\", got %q", r.Visibility))
		}
		if strings.TrimSpace(r.DefaultBranch) == "" || strings.ContainsAny(r.DefaultBranch, " \t") {
			add("default_branch", fmt.Sprintf("invalid branch name %q", r.DefaultBranch))
		}
	}
	r.HasIssues = boolOr(e.HasIssues, base.HasIssues, !r.IsFork())
	r.HasWiki = boolOr(e.HasWiki, base.HasWiki, false)
	r.DeleteBranchOnMerge = boolOr(e.DeleteBranchOnMerge, base.DeleteBranchOnMerge, true)

	r.BlockForcePush = boolOr(e.BlockForcePush, base.BlockForcePush, false)

	methods := e.MergeMethods
	if methods == nil {
		methods = base.MergeMethods
	}
	if methods == nil {
		methods = []string{MergeSquash}
	}
	seen := map[string]bool{}
	for _, m := range methods {
		switch m {
		case MergeCommit, MergeSquash, MergeRebase:
			if !seen[m] {
				seen[m] = true
				r.MergeMethods = append(r.MergeMethods, m)
			}
		default:
			add("merge_methods", fmt.Sprintf("unknown method %q (allowed: merge, squash, rebase)", m))
		}
	}
	if len(methods) == 0 {
		add("merge_methods", "at least one merge method is required")
	}
	return r, errs
}

func strOr(v, fallback *string, last string) string {
	switch {
	case v != nil:
		return *v
	case fallback != nil:
		return *fallback
	}
	return last
}

func boolOr(v, fallback *bool, last bool) bool {
	switch {
	case v != nil:
		return *v
	case fallback != nil:
		return *fallback
	}
	return last
}
