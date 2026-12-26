# Autonomy
Single Go binary for independent autonomous operating loops. Follow CONTRIBUTING.md and SECURITY.md.
- Run `just check` before pushing; `just run` starts the local preview.
- Never commit database state, private config, credentials, logs, or run evidence.
- Keep execution receipts distinct from independently verified business outcomes.
- Only operator-configured argv can execute. The UI/API cannot authorize arbitrary commands.
- Keep schedules disabled by default. Do not enable real integration schedules, expand authority or deploy without explicit owner approval.
