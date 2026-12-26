# Contributing

Contributions should make autonomous operating loops more reliable, legible or useful, not add complexity for its own sake.

## Development

1. Use the supported Go version listed in `go.mod` and Python 3/Node for the development checks.
2. Read the architecture and security guidance. Run `just run` or `go run . -config config.example.json` with disposable data.
3. Run `just check` before opening a PR. Tests must use inert fixtures by default; never require real credentials, agent quota or external business actions in CI.

Small, focused changes are preferred. Explain the problem, the change, and evidence from tests. For UI changes, include screenshots and a real browser verification of affected paths at desktop and mobile widths. Add a regression test for a bug. Do not treat a green build as evidence of business success.

Keep private state, local configuration, session information, credentials and run output untracked. Do not include secrets or private user material in examples, issues or screenshots.

## Review and release

Respect the repository's review and status checks. Do not bypass protections, merge uncertain effects, or expand executor privileges as part of a fix. Production or public distribution is a separate approval gate; a passing PR is not permission to tag or publish a release.

Please use GitHub issues for bugs, proposals and reproducible steps. For possible security issues, follow [SECURITY.md](SECURITY.md) instead of posting exploitable details publicly.
