# GitHub, GitLab and Bitbucket

The engine posts its pre-merge results where your team reviews code:

| Host | On the pull / merge request | Native report |
|---|---|---|
| GitHub | One comment, updated in place on every run | SARIF in code scanning |
| GitLab | One merge request note, updated in place | Code Quality report (`scan --format gitlab`), shown in the merge request |
| Bitbucket | One pull request comment, updated in place | Code Insights report with one annotation per finding |

Comments carry each finding's risk and fix, with the model's verdict and drafts when model assist is on. They are found again by a hidden marker, so a run never adds a second comment. **A public repository never receives runtime evidence**: findings seen in production are shown there as pre-merge findings, with no production numbers.

The console's **Integrations** page covers GitHub sign-in and OpenTelemetry. CI pull request comments are set up with the files below, and checked with `POST /api/integrations/{host}/test` (or `tomosu publish`).

## GitHub

PR comments from CI use the workflow's own `GITHUB_TOKEN` (below). Signing in to the console with GitHub, and opening fix pull requests when someone clicks Accept, use your own GitHub App instead: see [github.md](github.md).

Use the GitHub Action ([`action/README.md`](../action/README.md)). It scans pull requests, posts the comment and uploads SARIF. The console shows a ready workflow file.

## GitLab

Add to `.gitlab-ci.yml` (also shown in the console):

```yaml
reliability:
  stage: test
  image: { name: ghcr.io/tomosuai/tomosu:latest, entrypoint: [""] }
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
  script:
    - tomosu scan . --format gitlab --out gl-code-quality-report.json || true
    - tomosu scan . --format json --out results.json || true
    - tomosu publish --to gitlab --report results.json
  artifacts:
    reports:
      codequality: gl-code-quality-report.json
```

Create a **project access token** with the `api` scope and add it as the CI/CD variable `GITLAB_TOKEN` (masked). The project, API URL and merge request come from GitLab's own CI variables.

## Bitbucket

Add to `bitbucket-pipelines.yml`:

```yaml
pipelines:
  pull-requests:
    '**':
      - step:
          name: reliability
          image: ghcr.io/tomosuai/tomosu:latest
          script:
            - tomosu scan . --format json --out results.json || true
            - tomosu publish --to bitbucket --report results.json
```

Create a **repository access token** with pull-request write and repository read, and add it as the secured variable `BITBUCKET_TOKEN`. The workspace, repository, pull request and commit come from Bitbucket's own variables.

## `publish`

```bash
tomosu publish --to github|gitlab|bitbucket --report results.json [--pr N] [--repo R] [--api URL] [--dry-run]
```

Each value is taken from the first place that has it: the flags, then the config (`integrations.<host>.repo`, `.api`, `.token`, or the matching `TOMOSU_INTEGRATIONS_*` variables), then the CI's own variables (`GITHUB_REPOSITORY`/`GITHUB_TOKEN`, `CI_PROJECT_ID`/`CI_API_V4_URL`/`CI_MERGE_REQUEST_IID`/`GITLAB_TOKEN`, `BITBUCKET_WORKSPACE`/`BITBUCKET_REPO_SLUG`/`BITBUCKET_PR_ID`/`BITBUCKET_COMMIT`/`BITBUCKET_TOKEN`). `--dry-run` prints the comment and posts nothing. A self-hosted GitLab or GitHub Enterprise needs `--api` (or `integrations.<host>.api`).
