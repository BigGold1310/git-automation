package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	gh "github.com/google/go-github/v90/github"

	"github.com/BigGold1310/git-automation/internal/config"
	"github.com/BigGold1310/git-automation/internal/target"
)

// rulesetName identifies the one ruleset this tool owns. Other rulesets and
// classic branch protection are never touched.
const rulesetName = "git-automation: block force push"

// protectedRef is the configured default branch. Forks have none configured, so
// whatever their default branch is gets protected.
func protectedRef(spec config.Repo) string {
	if spec.DefaultBranch == "" {
		return "~DEFAULT_BRANCH"
	}
	return "refs/heads/" + spec.DefaultBranch
}

func desiredRuleset(spec config.Repo) gh.RepositoryRuleset {
	return gh.RepositoryRuleset{
		Name:        rulesetName,
		Target:      gh.Ptr(gh.RulesetTargetBranch),
		Enforcement: gh.RulesetEnforcementActive,
		Conditions: &gh.RepositoryRulesetConditions{
			RefName: &gh.RepositoryRulesetRefConditionParameters{
				Include: []string{protectedRef(spec)},
				Exclude: []string{},
			},
		},
		Rules: &gh.RepositoryRulesetRules{NonFastForward: &gh.EmptyRuleParameters{}},
	}
}

func rulesetMatches(spec config.Repo, rs *gh.RepositoryRuleset) bool {
	ref := rs.GetConditions().GetRefName()
	return rs.Enforcement == gh.RulesetEnforcementActive &&
		ref != nil && slices.Equal(ref.Include, []string{protectedRef(spec)}) && len(ref.Exclude) == 0 &&
		rs.GetRules().GetNonFastForward() != nil
}

// findRuleset returns the ruleset owned by this tool, or nil if there is none.
func (t *Target) findRuleset(ctx context.Context, owner, repo string) (*gh.RepositoryRuleset, error) {
	opts := &gh.RepositoryListRulesetsOptions{
		IncludesParents: gh.Ptr(false), ListOptions: gh.ListOptions{PerPage: 100},
	}
	for {
		list, resp, err := t.client.Repositories.GetAllRulesets(ctx, owner, repo, opts)
		if err != nil {
			return nil, err
		}
		for _, rs := range list {
			if rs.Name == rulesetName {
				// The list omits conditions and rules.
				full, _, err := t.client.Repositories.GetRuleset(ctx, owner, repo, rs.GetID(), false)
				return full, err
			}
		}
		if resp.NextPage == 0 {
			return nil, nil
		}
		opts.Page = resp.NextPage
	}
}

// setRuleset creates the ruleset, or updates the one with the given id.
func (t *Target) setRuleset(ctx context.Context, spec config.Repo, id int64) error {
	var err error
	if id == 0 {
		_, _, err = t.client.Repositories.CreateRuleset(ctx, spec.GitHubOwner, spec.Name, desiredRuleset(spec))
	} else {
		_, _, err = t.client.Repositories.UpdateRuleset(ctx, spec.GitHubOwner, spec.Name, id, desiredRuleset(spec))
	}
	switch {
	case err == nil:
		return nil
	case needsPaidPlan(err):
		return &target.WarningError{Err: fmt.Errorf("block force push: %w", err)}
	}
	return fmt.Errorf("block force push: %w", err)
}

// needsPaidPlan reports GitHub's answer for rulesets on a private repository of
// a free account.
func needsPaidPlan(err error) bool {
	var er *gh.ErrorResponse
	return errors.As(err, &er) && isStatus(err, http.StatusForbidden) && strings.Contains(er.Message, "Upgrade to")
}
