# Changelog

## [Unreleased] - 2026-06-23 (bug fix)

### Fixed
- Long-poll `FetchNextJob` was timing out ("context deadline exceeded while awaiting headers"). The gateway long-polls for ~30s before returning 204, but the Go client timeout was only 35s — too tight once TLS handshake, network latency, and any reverse proxy are added. Introduced a dedicated `longPollClient` with a 60s timeout (reused across polls instead of allocated per request, restoring connection keep-alive). A long-poll timeout is now treated as "no job" and re-polled quietly, instead of being logged as an error and triggering a 5s backoff.
- `StartJob`, `SubmitResult`, `FailJob`, and `UpdateModels` were not checking HTTP response status codes — any 4xx/5xx from the gateway was silently treated as success. Added `checkStatus` helper that reads the body and returns a descriptive error on non-2xx responses.
- `processJob` continued to run Ollama inference even when `StartJob` failed, causing `SubmitResult` to hit the gateway with the job still in `claimed` state (not `running`), resulting in a 422 that was also silently ignored. Now `processJob` aborts and records a failure immediately if `StartJob` returns an error.



### Added
- Dynamic dashboard port binding: tries `dashboard_port` (default 3000) and increments up to 10 times if the port is in use; falls back to an OS-assigned port as a last resort. Actual URL is logged on startup.
- `--port` CLI flag and `dashboard_port` YAML config key to override the preferred dashboard port
- Rich local status dashboard at http://localhost:3000 (or whichever port was free)
  - Live activity feed: last 50 jobs with status badges (processing/completed/failed), model used, relative start time, duration, token counts (input/out), and error message
  - Stats row: worker status, Ollama health, active jobs (with pulse animation), model count, jobs done, jobs failed, tokens generated, credits balance
  - Live uptime counter in the header
  - Go Online / Go Offline toggle button in the header
  - Models table and credits panel with payout button
  - Polls /api/status + /api/activity every 3 s, models every 15 s, credits every 30 s
- `Loop.Snapshot()` — lock-safe snapshot of worker state (online, models, uptime, counters)
- `Loop.RecentJobs()` — returns a copy of the last 50 `JobRecord` entries
- Job lifecycle tracking in `Loop`: `recordJobStarted`, `recordJobCompleted`, `recordJobFailed`
  - Tracks per-job: status, model, started_at, completed_at, input/output tokens, duration_ms, error
  - Aggregates: active_jobs counter, jobs_done, jobs_failed, tokens_generated, startedAt
- `GET /api/activity` — returns recent job records as JSON
- `POST /api/toggle` — toggles worker online/offline state
- Enhanced `GET /api/status` — now includes uptime_seconds, started_at, active_jobs, jobs_done, jobs_failed, tokens_generated, model_count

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
