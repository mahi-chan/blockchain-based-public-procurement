# assignment

<!-- dotclaude-ci:start -->
## CI (GitHub Actions: .github/workflows/ci.yml)
Stages on every push: init (lint) → unit tests, type checking, security scan → integration tests (uses GitHub
secrets) → build. CI does the heavy verification so Claude doesn't spend tokens on it:
- Locally, run only the fast unit tests in `.claude/test-cmd`. Don't run integration tests, type checkers, security
  scanners or builds locally unless you're debugging a CI failure in that stage.
- After pushing a branch, don't wait on or poll CI. If the user asks, or a CI failure is reported, use the
  ci-triage subagent: it reads only the failed job's log and returns a fix brief for coder or debugger.
- Secret-scan failures mean a credential was committed: tell the user to rotate it; removing it from code isn't enough.
- If the default branch is protected (pushes to it are rejected), finish work on a branch: push it and open a pull
  request with `gh pr create --fill`. Never try to push to or force the default branch. The user merges with "ship".
- Secrets for integration tests live in GitHub (from the local, git-ignored `.env.ci`). Never write secret values
  into code, tests, logs or commits.
<!-- dotclaude-ci:end -->
