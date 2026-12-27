# git-automation

Declare your GitHub repositories in one file, `repos.yaml`. A small Go tool
reconciles GitHub to match it. It is stateless: each run compares the file with
what GitHub reports and fixes the differences. It never deletes anything.

**Status:** phase 1 of 3.

| Phase | What | State |
|---|---|---|
| 1 | GitHub provisioning (create/update repos, optional forks) | done |
| 2 | Same repo structure on GitLab (forks excluded) | planned |
| 3 | Nightly push-mirror GitHub -> GitLab, GitLab token rotation | planned |

## How it works

1. Reads `repos.yaml`, merges `defaults` into each repo, validates it (all
   problems are reported at once).
2. Lists the repositories of `github_owner` and reads each configured one.
3. Plans one action per repo: `create`, `create-fork`, `update` (only the
   differing fields), or `noop`. Running it twice changes nothing the second time.
4. Applies the actions (unless `--dry-run`), continues after a failure, prints a
   summary table, and exits non-zero if anything failed.
5. Warns about repos on GitHub that are not in the config (`not managed`). Those
   are left alone.

## repos.yaml

```yaml
github_owner: my-user-or-org   # global: the one owner this file manages

defaults:                      # normal repositories
  visibility: private          # private | public
  default_branch: main
  has_issues: true
  has_wiki: false
  delete_branch_on_merge: true
  merge_methods: [squash]      # any of: merge, squash, rebase (at least one)
  block_force_push: true       # default: false

fork_defaults:                 # forks only (see below)
  has_issues: false
  has_wiki: false
  delete_branch_on_merge: true
  merge_methods: [squash]

repos:
  my-app:
    description: "My application"
  my-lib:
    description: "A reusable library"
    visibility: public
    merge_methods: [squash, rebase]
  my-fork:
    fork_of: upstream-owner/upstream-repo
    description: "My fork"
```

Unknown keys are rejected, and all problems are reported at once. Built-in
fallbacks when a key is missing everywhere: private, `main`, issues on, wiki off,
delete branch on merge on, squash only. `github_owner` has no fallback and is
global: it cannot be set in `defaults` or per repo.

### Add a repository

Add an entry under `repos:` and push to `main`. The workflow creates it.

### Forks

`fork_of: owner/repo` makes the entry a fork of that upstream; the key under
`repos:` is the fork's name. Forks take their settings from `fork_defaults`, never
from `defaults`, so the two tables do not mix. A fork entry may set `description`,
`has_issues`, `has_wiki`, `delete_branch_on_merge`, `merge_methods` and
`block_force_push`.
`visibility` and `default_branch` are an error on a fork (and in `fork_defaults`):
GitHub inherits both from the upstream, so the tool never changes them. Without a
setting anywhere, a fork gets issues off (like a fresh GitHub fork), wiki off,
delete branch on merge on and squash only.

If the repo already exists, it must be a fork of the same upstream, otherwise the
run warns (nothing is deleted or recreated). GitHub allows one fork of an
upstream per account: if you already have one, GitHub answers a new fork request
with that fork under its current name, so use that name as the key. Forks are
created asynchronously by GitHub; the tool waits for them, then applies your
settings.

Fork problems are warnings, not failures: the run logs them, shows
`warning: ...` in the summary table and still exits 0. This covers a name
mismatch (see above), a repo that is not a fork of the expected upstream, and a
fork that does not show up in time. Fix the config or the existing fork, then re-run. All other
errors still fail the run.

### Force pushes

`block_force_push: true` keeps a ruleset named `git-automation: block force push`
on the default branch (for forks, whatever their default branch is). Setting it
back to `false` leaves the ruleset in place; delete it on GitHub. On a free
account GitHub offers rulesets for public repositories only: private ones are
skipped.

### Default branch

On a brand-new empty repo the first push decides the default branch. The tool
changes the default branch only once the configured branch exists. Until then
the plan says `deferred`, and a later run applies it.

## Run it

The image is built with [ko](https://ko.build) and published to
`ghcr.io/biggold1310/git-automation`. Make the package public so workflows of
other repos can pull it.

```sh
export GH_PROVISION_TOKEN=...          # see "Tokens"
docker run --rm -e GH_PROVISION_TOKEN \
  -v "$PWD/repos.yaml:/config/repos.yaml:ro" \
  ghcr.io/biggold1310/git-automation:latest \
  --config /config/repos.yaml --dry-run
```

On SELinux hosts (Fedora) use `:ro,z` for the volume. Or from source:
`go run ./cmd/reconcile --dry-run`.

| Flag | Meaning |
|---|---|
| `--config PATH` | config file (default `repos.yaml`) |
| `--dry-run` | only read from GitHub and log what would change |
| `--only NAME` | restrict to one repository (skips the "not managed" check) |
| `--verbose` | debug logging |
| `--version` | print version |

Exit codes: `0` ok, `1` at least one repo failed, `2` bad flags or config.

Environment: `GH_PROVISION_TOKEN` (required; an App installation token or a PAT), `GITHUB_API_URL` (optional, for
GitHub Enterprise; set automatically in Actions).

## Use it for your own repos

1. Click **Use this template** (enable "Template repository" in this repo's
   settings first) or copy `repos.yaml` and `.github/workflows/reconcile.yml`.
2. Edit `repos.yaml`.
3. Add the secret below and follow the first-run checklist.

The workflow pulls the published image. Pin it by setting the repository
variable `RECONCILE_IMAGE`, for example
`ghcr.io/biggold1310/git-automation:0.1.0`.

## Tokens

### GitHub App (recommended)

The workflow mints a short-lived (1 hour) installation token with
`actions/create-github-app-token` and passes it to the tool as
`GH_PROVISION_TOKEN`. No long-lived token is stored. Verified on a personal
account: an installation token can create a repository (`POST /user/repos`).
Not verified live: updating settings and forks with an App token.

1. **Settings -> Developer settings -> GitHub Apps -> New GitHub App.** Name and
   homepage as you like, untick **Webhook -> Active**, and set "Where can this
   GitHub App be installed" to *Only on this account*.
2. Repository permissions:

   | Permission | Level | Used for |
   |---|---|---|
   | Repository creation | Write | create repositories and forks |
   | Administration | Write | change settings (description, visibility, merge methods, default branch, rulesets) |
   | Contents | Read and write | default-branch check; GitHub requires it to read merge settings |
   | Secrets | Read and write | phase 3 only (rotating secrets); skip until then |
   | Metadata | Read | automatic |

   No organization or account permissions are needed.
3. Generate a **private key** (downloads a `.pem`) and note the **Client ID**
   (starts with `Iv`).
4. **Install App** on your account (or organization): *All repositories*. Creating
   an App does not install it; without the installation the token step fails
   with a 404.
5. In this repository under **Settings -> Secrets and variables -> Actions**:
   - **Variable** (repository level, not an environment) `GH_APP_CLIENT_ID` = the Client ID.
   - **Secret** `GH_APP_PRIVATE_KEY` = the whole `.pem`, including the BEGIN/END lines.

Behaviour with an App token on a **personal account**: GitHub does not allow
`GET /user` or `GET /user/repos` for installation tokens, so the tool reads each
configured repository directly, and the "not managed" warning is skipped there.
The App installation decides which account is managed, so install it only on the
account named in `github_owner`. Organizations are still listed.

### Fallback: `GH_PROVISION_TOKEN` (repository secret, a PAT)

Used when `GH_APP_CLIENT_ID` is not set.

- **Organization:** a fine-grained PAT with resource owner = the org, access to
  all repositories, and permissions **Administration: read and write**,
  **Contents: read and write** and **Metadata: read**.
- **Personal account:** fine-grained PATs cannot create repositories on a
  personal account, so use a **classic PAT with the `repo` scope**.

Do not use a token with more access than this. The tool never needs `delete_repo`.

### What the workflow itself needs

`permissions: contents: read` only. Pushing the image uses `GITHUB_TOKEN` with
`packages: write` in the `image` workflow.

## First run checklist

- [ ] Set up the GitHub App (or create the `GH_PROVISION_TOKEN` PAT) as described above.
- [ ] Add the variable and secret under **Settings -> Secrets and variables -> Actions**.
- [ ] Replace `CHANGE-ME` in `repos.yaml` and list your repos.
- [ ] Run the **reconcile** workflow manually with `dry_run` checked (the
      default for manual runs). Read the plan in the log and the summary table.
- [ ] Check the `not managed` warnings: those repos exist but are not in the file.
- [ ] Run it again with `dry_run` unchecked.
- [ ] From now on, a push that changes `repos.yaml` and a schedule (every 15
      minutes) keep GitHub in line with the file. Edit the `cron` line in
      `.github/workflows/reconcile.yml` to change that.

Scheduled and push-triggered runs are live runs. Until you have done the dry run,
disable the workflow or leave `repos.yaml` with the `CHANGE-ME` owner.

## Renovate

The `renovate` workflow runs self-hosted [Renovate](https://docs.renovatebot.com)
every 4 hours on every repository its GitHub App is installed on, except
archived repositories and forks. A repository without a Renovate config first
gets an onboarding pull request; updates start once it is merged.

### Custom commands

`postUpgradeTasks` commands run only if allowed for that repository in
`renovate/allowed-commands.json` (repository name -> list of regular
expressions). Each repository runs in its own job with a token limited to it.

### Setup

1. Create a second GitHub App (keep it apart from the provisioning App), webhook
   off. Repository permissions: **Contents**, **Pull requests**, **Issues**,
   **Workflows**, **Checks**, **Commit statuses** read and write;
   **Administration** and **Dependabot alerts** read. Organization permission
   (organizations only): **Members** read.
2. Install it on your account: *All repositories*.
3. In this repository add the variable `RENOVATE_APP_CLIENT_ID` and the secret
   `RENOVATE_APP_PRIVATE_KEY`.
4. Run the workflow manually (dry run is the default) and check the logs.
5. Delete Renovate workflows in other repositories, and do not also install the
   hosted Renovate app, so that only one bot manages each repository.

Logs and job names of a public repository are public, including those for your
private repositories.

## Releases

Commits must follow [Conventional Commits](https://www.conventionalcommits.org);
pull requests are checked with [cocogitto](https://docs.cocogitto.io). Run
`cog install-hook --all` once to check locally too.

On every push to `main` the `release` workflow tags the next version and
publishes the image (including `latest`): `fix:` is a patch release, `feat:` a
minor one, and a breaking change (`feat!:`) a major one (a minor one before
1.0.0). Other types such as `docs:`, `ci:` or `chore:` release nothing.

## Development

Tools are pinned in `mise.toml` (`mise install`).

```sh
go test ./...          # unit tests, HTTP mocked with httptest; no network
go vet ./...
VERSION=dev KO_DOCKER_REPO=example.invalid/x ko build ./cmd/reconcile --bare --push=false --tarball img.tar
```

Layout: `internal/config` (load + validate), `internal/github` (plan + apply via
[go-github](https://github.com/google/go-github)), `internal/httpx` (retry on
429, rate-limit 403 and 5xx; POST is never retried on 5xx), `internal/runner`
(orchestration, exit codes), `internal/report` (summary table, secret masking),
`internal/target` (the interface a GitLab target will implement in phase 2).

Tokens are sent only in the `Authorization` header and every log line passes
through a masking writer.

Actions in the workflows are pinned to commit SHAs. Update them deliberately.

## Limits

- Only a user account you own or an organization can be managed.
- Repo renames are not tracked: a renamed repo looks like a new one.
- Settings not listed above (branch protection, other rulesets, topics) are not managed yet.
# git-automation
# git-automation
