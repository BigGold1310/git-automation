// Package github reconciles GitHub repositories with the desired config.
package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	gh "github.com/google/go-github/v90/github"

	"github.com/BigGold1310/git-automation/internal/config"
	"github.com/BigGold1310/git-automation/internal/httpx"
	"github.com/BigGold1310/git-automation/internal/target"
)

// Target implements target.Target for GitHub.
type Target struct {
	client    *gh.Client
	log       *slog.Logger
	sleep     func(time.Duration) // used while waiting for a fork to appear
	forkPolls int
}

var _ target.Target = (*Target)(nil)

// NewClient builds a go-github client that authenticates with token and
// retries transient failures. baseURL may be empty for api.github.com.
func NewClient(token, baseURL string) (*gh.Client, error) {
	opts := []gh.ClientOptionsFunc{
		gh.WithAuthToken(token),
		gh.WithTransport(httpx.NewRetry(http.DefaultTransport)),
		gh.WithTimeout(60 * time.Second),
		gh.WithUserAgent("git-automation"),
	}
	if baseURL != "" {
		if !strings.HasSuffix(baseURL, "/") {
			baseURL += "/"
		}
		opts = append(opts, gh.WithURLs(&baseURL, nil))
	}
	return gh.NewClient(opts...)
}

// New returns a GitHub target using client.
func New(client *gh.Client, log *slog.Logger) *Target {
	return &Target{client: client, log: log, sleep: time.Sleep, forkPolls: 20}
}

// Name implements target.Target.
func (t *Target) Name() string { return "github" }

type ownerInfo struct {
	isOrg bool
	// unlisted is set for a personal account reached with an App installation
	// token: GET /user/repos is not available to such tokens, so repositories are
	// read one by one and "not managed" warnings are skipped.
	unlisted bool
	repos    map[string]*gh.Repository // lower-case name -> listed repository
	err      error
}

// Plan implements target.Target. It only issues GET requests.
func (t *Target) Plan(ctx context.Context, req target.PlanRequest) (target.Plan, error) {
	selfLogin, appToken, err := t.whoAmI(ctx)
	if err != nil {
		return target.Plan{}, err
	}

	owners := map[string]*ownerInfo{}
	for _, s := range req.All {
		if _, ok := owners[s.GitHubOwner]; !ok {
			owners[s.GitHubOwner] = t.loadOwner(ctx, s.GitHubOwner, selfLogin, appToken)
		}
	}

	var plan target.Plan
	for _, spec := range req.Specs {
		plan.Actions = append(plan.Actions, t.planOne(ctx, spec, owners[spec.GitHubOwner]))
	}
	if req.CheckUnmanaged {
		plan.Warnings = unmanaged(req.All, owners)
	}
	return plan, nil
}

// whoAmI identifies the authenticated user. GitHub App installation tokens have
// no user, so GET /user answers 403 (or 404) for them: that is reported as
// appToken and the login stays empty. Bad credentials (401) abort the run.
func (t *Target) whoAmI(ctx context.Context) (login string, appToken bool, err error) {
	self, _, err := t.client.Users.Get(ctx, "")
	switch {
	case err == nil:
		t.log.Debug("authenticated", "login", self.GetLogin())
		return self.GetLogin(), false, nil
	case isStatus(err, http.StatusForbidden) || isStatus(err, http.StatusNotFound):
		t.log.Debug("token has no user; assuming a GitHub App installation token")
		return "", true, nil
	default:
		return "", false, fmt.Errorf("authenticate: %w", err)
	}
}

func (t *Target) loadOwner(ctx context.Context, owner, selfLogin string, appToken bool) *ownerInfo {
	info := &ownerInfo{repos: map[string]*gh.Repository{}}
	u, _, err := t.client.Users.Get(ctx, owner)
	if err != nil {
		info.err = fmt.Errorf("look up owner %q: %w", owner, err)
		return info
	}
	info.isOrg = u.GetType() == "Organization"
	if !info.isOrg {
		if appToken {
			// The installation decides which account is reachable.
			info.unlisted = true
			return info
		}
		if !strings.EqualFold(u.GetLogin(), selfLogin) {
			info.err = fmt.Errorf("owner %q is another user; only your own account or an organization can be managed", owner)
			return info
		}
	}
	repos, err := t.listRepos(ctx, owner, info)
	if err != nil {
		info.err = fmt.Errorf("list repositories of %q: %w", owner, err)
		return info
	}
	for _, r := range repos {
		info.repos[strings.ToLower(r.GetName())] = r
	}
	return info
}

func (t *Target) listRepos(ctx context.Context, owner string, info *ownerInfo) ([]*gh.Repository, error) {
	var all []*gh.Repository
	page := 1
	for page != 0 {
		var (
			repos []*gh.Repository
			resp  *gh.Response
			err   error
		)
		if info.isOrg {
			repos, resp, err = t.client.Repositories.ListByOrg(ctx, owner, &gh.RepositoryListByOrgOptions{
				Type: "all", ListOptions: gh.ListOptions{Page: page, PerPage: 100},
			})
		} else {
			repos, resp, err = t.client.Repositories.ListByAuthenticatedUser(ctx, &gh.RepositoryListByAuthenticatedUserOptions{
				Affiliation: "owner", ListOptions: gh.ListOptions{Page: page, PerPage: 100},
			})
		}
		if err != nil {
			return nil, err
		}
		all = append(all, repos...)
		page = resp.NextPage
	}
	return all, nil
}

func (t *Target) planOne(ctx context.Context, spec config.Repo, info *ownerInfo) target.Action {
	a := target.Action{Repo: spec.Name}
	if info.err != nil {
		return failed(a, "%v", info.err)
	}
	var cur *gh.Repository
	if _, listed := info.repos[strings.ToLower(spec.Name)]; listed || info.unlisted {
		full, _, err := t.client.Repositories.Get(ctx, spec.GitHubOwner, spec.Name)
		switch {
		case err == nil:
			cur = full
		case info.unlisted && isStatus(err, http.StatusNotFound):
			// not there (or not visible to the installation): create it
		default:
			return failed(a, "get repository: %v", err)
		}
	}
	pc := planCtx{OwnerIsOrg: info.isOrg}
	if cur != nil && spec.DefaultBranch != "" && cur.GetDefaultBranch() != spec.DefaultBranch {
		exists, err := t.branchExists(ctx, spec.GitHubOwner, spec.Name, spec.DefaultBranch)
		if err != nil {
			return failed(a, "check default branch: %v", err)
		}
		pc.BranchExists = exists
	}
	if cur != nil && spec.BlockForcePush {
		rs, err := t.findRuleset(ctx, spec.GitHubOwner, spec.Name)
		switch {
		case needsPaidPlan(err):
			pc.NoRulesets = true
		case err != nil:
			return failed(a, "read rulesets: %v", err)
		}
		pc.Ruleset = rs
	}
	return planRepo(spec, cur, pc)
}

func (t *Target) branchExists(ctx context.Context, owner, repo, branch string) (bool, error) {
	_, _, err := t.client.Repositories.GetBranch(ctx, owner, repo, branch, 0)
	if err == nil {
		return true, nil
	}
	if isStatus(err, http.StatusNotFound) {
		return false, nil
	}
	return false, err
}

// unmanaged lists non-archived repositories that exist remotely but not in the config.
func unmanaged(all []config.Repo, owners map[string]*ownerInfo) []string {
	configured := map[string]bool{}
	for _, s := range all {
		configured[strings.ToLower(s.GitHubOwner+"/"+s.Name)] = true
	}
	var out []string
	for owner, info := range owners {
		if info.unlisted {
			continue // cannot list repositories of a personal account with an App token
		}
		for lname, r := range info.repos {
			if r.GetArchived() || configured[strings.ToLower(owner)+"/"+lname] {
				continue
			}
			out = append(out, fmt.Sprintf("github: not managed: %s/%s", owner, r.GetName()))
		}
	}
	sort.Strings(out)
	return out
}

// Apply implements target.Target.
func (t *Target) Apply(ctx context.Context, a target.Action) error {
	p, ok := a.Data.(payload)
	if !ok {
		return fmt.Errorf("internal error: action for %q has no payload", a.Repo)
	}
	var err error
	switch a.Kind {
	case target.Create:
		err = t.create(ctx, p)
	case target.CreateFork:
		err = t.fork(ctx, p)
	case target.Update:
		if p.Edit != nil {
			err = t.edit(ctx, p.Spec, p.Edit)
		}
	default:
		return fmt.Errorf("internal error: cannot apply %q", a.Kind)
	}
	if err != nil || !p.SetRuleset {
		return err
	}
	return t.setRuleset(ctx, p.Spec, p.RulesetID)
}

func (t *Target) create(ctx context.Context, p payload) error {
	org := ""
	if p.OwnerIsOrg {
		org = p.Spec.GitHubOwner
	}
	if _, _, err := t.client.Repositories.Create(ctx, org, p.Edit); err != nil {
		return fmt.Errorf("create repository: %w", err)
	}
	return nil
}

func (t *Target) fork(ctx context.Context, p payload) error {
	spec := p.Spec
	up := strings.SplitN(spec.ForkOf, "/", 2)
	opts := &gh.RepositoryCreateForkOptions{Name: spec.Name}
	if p.OwnerIsOrg {
		opts.Organization = spec.GitHubOwner
	}
	created, _, err := t.client.Repositories.CreateFork(ctx, up[0], up[1], opts)
	var accepted *gh.AcceptedError
	if err != nil && !errors.As(err, &accepted) { // 202 Accepted: fork is created asynchronously
		return fmt.Errorf("fork %s: %w", spec.ForkOf, err)
	}
	// The 202 body names the fork GitHub actually creates. If you already have
	// a fork of the upstream, GitHub may answer with that one under another name.
	if got := created.GetFullName(); got != "" {
		t.log.Debug("fork accepted", "repo", spec.Name, "full_name", got)
		want := spec.GitHubOwner + "/" + spec.Name
		if !strings.EqualFold(got, want) {
			return &target.WarningError{Err: fmt.Errorf("GitHub answered the fork request with %s, not %s (an existing fork of %s?); use that name in the config, or rename or remove the existing fork", got, want, spec.ForkOf)}
		}
	}
	cur, err := t.waitForRepo(ctx, spec.GitHubOwner, spec.Name)
	if err != nil {
		return err
	}
	edit, details := diff(spec, cur, false) // a fork keeps its upstream's default branch
	if len(details) == 0 {
		return nil
	}
	t.log.Debug("applying settings to new fork", "repo", spec.Name, "changes", details)
	return t.edit(ctx, spec, edit)
}

// waitForRepo polls until a freshly forked repository is readable.
func (t *Target) waitForRepo(ctx context.Context, owner, name string) (*gh.Repository, error) {
	for i := 0; i < t.forkPolls; i++ {
		repo, _, err := t.client.Repositories.Get(ctx, owner, name)
		if err == nil {
			return repo, nil
		}
		if !isStatus(err, http.StatusNotFound) {
			return nil, fmt.Errorf("wait for fork: %w", err)
		}
		t.sleep(min(time.Duration(i+1)*2*time.Second, 15*time.Second))
	}
	return nil, &target.WarningError{Err: fmt.Errorf("fork %s/%s is not readable after %d attempts (still being created, or the token cannot see it); check github.com/%s/%s, then re-run to apply settings", owner, name, t.forkPolls, owner, name)}
}

func (t *Target) edit(ctx context.Context, spec config.Repo, edit *gh.Repository) error {
	if _, _, err := t.client.Repositories.Edit(ctx, spec.GitHubOwner, spec.Name, edit); err != nil {
		return fmt.Errorf("update repository: %w", err)
	}
	return nil
}

func isStatus(err error, code int) bool {
	var er *gh.ErrorResponse
	return errors.As(err, &er) && er.Response != nil && er.Response.StatusCode == code
}
