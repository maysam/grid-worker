# Changelog

## [Unreleased] - 2026-06-18

### Added
- README.md with full open-source developer guide: security transparency table, architecture diagram, data flow, build instructions (native + cross-compile + goreleaser), configuration reference, running as systemd service, development workflow, contributing guide
- Initial Go agent implementation
- Config loading from ~/.grid-worker/config.yaml and CLI flags
- Structured JSON logger
- Ollama client: list models (GET /api/tags), generate (POST /api/generate, non-streaming)
- Gateway client: register, update models, long-poll job fetch, start job, submit result, fail job, get credits
- Worker loop: concurrent job polling via goroutines, model refresh ticker, online/offline toggle
- Local HTTP server on :3000 with embedded SPA dashboard
- Dashboard API: /api/status, /api/models, /api/credits, /api/credits/payout
- Embedded UI (vanilla JS SPA) showing status, models, credits
- System tray integration (getlantern/systray) with online/offline indicator and toggle
- goreleaser config for linux/darwin/windows amd64+arm64 cross-compilation
- Install script for one-line installation
