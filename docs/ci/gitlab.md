# GitLab CI

Two jobs:

- On merge requests: scan the changed lines and publish the findings as a code-quality-style artifact.
- On the default branch: publish a code index to your bucket.

The engine is built from source here. If you mirror a released binary or container image internally, use that instead.

```yaml
# .gitlab-ci.yml
variables:
  TOMOSU_INDEX_STORE: "s3://acme-code-indexes/shop"   # or gs://…, azblob://…
  # AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY: set as masked CI/CD variables,
  # or use GitLab OIDC (id_tokens) with an IAM role and AWS_WEB_IDENTITY_TOKEN_FILE.

.engine: &engine
  image: golang:1.27-bookworm
  before_script:
    - git clone --depth 1 https://github.com/tomosuai/tomosu /tmp/engine-src
    - (cd /tmp/engine-src/engine && go mod download && go build -trimpath -o /usr/local/bin/tomosu ./cmd/engine)

reliability-scan:
  <<: *engine
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
  variables:
    GIT_DEPTH: 0
  script:
    - git fetch origin "$CI_MERGE_REQUEST_TARGET_BRANCH_NAME"
    - tomosu scan --diff "origin/$CI_MERGE_REQUEST_TARGET_BRANCH_NAME" --format sarif --out tomosu.sarif .
    - tomosu scan --diff "origin/$CI_MERGE_REQUEST_TARGET_BRANCH_NAME" .
  artifacts:
    when: always
    paths: [tomosu.sarif]

code-index:
  <<: *engine
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
  script:
    - tomosu index . --pack --out dist/indexes --service shop --commit "$CI_COMMIT_SHA"
    - tomosu index push dist/indexes      # reads $TOMOSU_INDEX_STORE
```

To sign indexes, store the private key JSON from `tomosu keys generate` as a file-type CI/CD variable (here `INDEX_SIGN_KEY`). Then build with `--sign-key "$INDEX_SIGN_KEY"`.

`index push` exits with `1` if any package failed to upload, so the job fails and can be retried safely: packages already stored are skipped.
