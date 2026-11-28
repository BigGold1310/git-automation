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
	Visibility          string // "private" or "public"
	DefaultBranch       string
	HasIssues           bool
	HasWiki             bool
	DeleteBranchOnMerge bool
	MergeMethods        []string // subset of merge, squash, rebase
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

// settings mirrors the YAML keys; pointers distinguish "unset" from zero values.
type settings struct {
	GitHubOwner         *string  `yaml:"github_owner"`
	Description         *string  `yaml:"description"`
	Visibility          *string  `yaml:"visibility"`
	DefaultBranch       *string  `yaml:"default_branch"`
	HasIssues           *bool    `yaml:"has_issues"`
	HasWiki             *bool    `yaml:"has_wiki"`
	DeleteBranchOnMerge *bool    `yaml:"delete_branch_on_merge"`
	MergeMethods        []string `yaml:"merge_methods"`
	ForkOf              *string  `yaml:"fork_of"`
}

type file struct {
	Defaults settings            `yaml:"defaults"`
	Repos    map[string]settings `yaml:"repos"`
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
	if cfg.Defaults.ForkOf != nil {
		errs = append(errs, "defaults.fork_of: not allowed in defaults, set it per repo")
	}
	if cfg.Defaults.Description != nil {
		errs = append(errs, "defaults.description: not allowed in defaults, set it per repo")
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
		repo, problems := merge(name, cfg.Defaults, cfg.Repos[name])
		errs = append(errs, problems...)
		repos = append(repos, repo)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return repos, nil
}

func merge(name string, def, s settings) (Repo, []string) {
	p := "repos." + name
	var errs []string
	add := func(field, msg string) { errs = append(errs, fmt.Sprintf("%s.%s: %s", p, field, msg)) }

	if !repoNameRe.MatchString(name) || name == "." || name == ".." {
		errs = append(errs, fmt.Sprintf("%s: invalid repository name (allowed: letters, digits, '.', '_', '-')", p))
	}

	r := Repo{
		Name:                name,
		GitHubOwner:         strOr(s.GitHubOwner, def.GitHubOwner, ""),
		Description:         strOr(s.Description, nil, ""),
		Visibility:          strOr(s.Visibility, def.Visibility, "private"),
		DefaultBranch:       strOr(s.DefaultBranch, def.DefaultBranch, "main"),
		HasIssues:           boolOr(s.HasIssues, def.HasIssues, true),
		HasWiki:             boolOr(s.HasWiki, def.HasWiki, false),
		DeleteBranchOnMerge: boolOr(s.DeleteBranchOnMerge, def.DeleteBranchOnMerge, true),
		ForkOf:              strOr(s.ForkOf, nil, ""),
	}

	if r.GitHubOwner == "" {
		add("github_owner", "required (set it in defaults or on the repo)")
	} else if !ownerRe.MatchString(r.GitHubOwner) {
		add("github_owner", fmt.Sprintf("invalid owner %q", r.GitHubOwner))
	}
	if r.Visibility != "private" && r.Visibility != "public" {
		add("visibility", fmt.Sprintf("must be \"private\" or \"public\", got %q", r.Visibility))
	}
	if strings.TrimSpace(r.DefaultBranch) == "" || strings.ContainsAny(r.DefaultBranch, " \t") {
		add("default_branch", fmt.Sprintf("invalid branch name %q", r.DefaultBranch))
	}
	if r.ForkOf != "" {
		if !forkOfRe.MatchString(r.ForkOf) {
			add("fork_of", fmt.Sprintf("must look like \"owner/repo\", got %q", r.ForkOf))
		} else if strings.EqualFold(r.ForkOf, r.GitHubOwner+"/"+name) {
			add("fork_of", "a repository cannot be a fork of itself")
		}
	}

	methods := s.MergeMethods
	if methods == nil {
		methods = def.MergeMethods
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
