# Jenkins

A declarative pipeline:

- On pull requests: scan the changed lines.
- On the main branch: publish a code index to your bucket.

It assumes a `tomosu` binary on the agent. Build it once from source with `make build`, or install it from your internal mirror.

```groovy
pipeline {
  agent any
  environment {
    TOMOSU_INDEX_STORE = 's3://acme-code-indexes/shop'   // or gs://…, azblob://…
  }
  stages {
    stage('Reliability scan') {
      when { changeRequest() }
      steps {
        sh 'git fetch origin "$CHANGE_TARGET"'
        sh 'tomosu scan --diff "origin/$CHANGE_TARGET" --format sarif --out tomosu.sarif .'
        sh 'tomosu scan --diff "origin/$CHANGE_TARGET" .'
      }
      post { always { archiveArtifacts artifacts: 'tomosu.sarif', allowEmptyArchive: true } }
    }
    stage('Code index') {
      when { branch 'main' }
      steps {
        withCredentials([
          usernamePassword(credentialsId: 'code-index-bucket', usernameVariable: 'AWS_ACCESS_KEY_ID', passwordVariable: 'AWS_SECRET_ACCESS_KEY'),
          file(credentialsId: 'code-index-sign-key', variable: 'INDEX_SIGN_KEY')
        ]) {
          sh 'tomosu index . --sign-key "$INDEX_SIGN_KEY" --out dist/indexes --service shop --commit "$GIT_COMMIT"'
          sh 'tomosu index push dist/indexes'
        }
      }
    }
  }
}
```

Leave out the `file(...)` credential and `--sign-key` if you don't sign indexes; use `--pack` instead.
