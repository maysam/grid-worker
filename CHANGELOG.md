# Changelog

## [Unreleased] - 2026-07-02 (Retry result submission instead of failing the job)

### Fixed
- **A job whose generation succeeded but whose result failed to post back was being marked failed.** `processJob` previously treated a `SubmitResult` error the same as a generation error: it called `FailJob`, discarding a result that Ollama had already produced (wasted compute, and a job that should have succeeded shows up as failed). Extracted the post-generation step into `Loop.submitResult`, which now retries `SubmitResult` once per `resultRetryInterval` (default 1 minute, overridable via `SetResultRetryInterval` in tests) until the gateway accepts it, instead of giving up. This intentionally ignores shutdown — losing a completed result would waste the generation that already ran, so `Loop.Shutdown`'s `wg.Wait()` will block until the result is delivered. `handleJobError` is now only used for generation failures (which still requeue-on-shutdown / fail-otherwise, since that work is repeatable). Replaced `TestProcessJob_SubmitResultFails_FailJobCalled` with `TestProcessJob_SubmitResultFails_RetriesUntilSuccess`, which simulates two transient failures before a successful submission and asserts `FailJob` is never called.

## [Unreleased] - 2026-07-01 (Authenticate with the API key, not a JWT)

### Changed
- **The worker now uses its API key as the credential for every gateway call**, matching the gateway's move to unified API-key auth (the short-lived worker JWT was removed server-side). `GatewayClient` renamed its `workerToken` field to `apiKey`: `Register` sets `apiKey` from the key it registers with (the gateway binds that key to the worker) and no longer stores the response's `worker_token` (now just an echo of the same key, kept only for information). `FetchNextJob`, the `do` lifecycle helper, and `GetCredits` all send `Authorization: Bearer <apiKey>`. `SetToken` → `SetAPIKey` (tests updated). No behavior change to job processing; this only swaps the credential. Requires the gateway with worker-bound API keys deployed — a worker's key is bound to it on its next `register`.

## [Unreleased] - 2026-06-30 (Simplify loop + cap Ollama memory)

### Fixed
- **Machine freeze / restart while a job runs.** The cause was memory, not concurrency (default `max_concurrent` is already 1): a single large model at its default context window (e.g. `qwen3:14b` at `num_ctx` 40960 ≈ 36GB) exceeds a 32GB machine, swaps hard, and locks up the OS. Added a new `ollama_num_ctx` config option (default **8192**, `0` = model default) wired into the Ollama `Generate` request's `Options{"num_ctx": ...}`. The KV cache scales with this value, so capping it keeps a 14B model around ~10GB and prevents the swap-to-death.

### Changed
- **Simplified the job loop's concurrency.** Replaced the previous design (N poller goroutines + a separate semaphore channel + a goroutine spawned per job) with a straightforward pool of `MaxConcurrent` workers that each fetch and process one job at a time. This removes the redundant double-bounding and the unbounded per-job goroutine spawning, and makes "one model at a time" obvious. Behavior is equivalent: concurrency is still capped at `MaxConcurrent`, in-flight jobs are still requeued on shutdown (the worker's `Generate` is cancelled via context, the job is requeued, then the worker exits; `Shutdown` waits on the same `WaitGroup`). Extracted `capabilities()` and a context-aware `sleep()` helper; dropped the manual `select { case <-ctx.Done() }` boilerplate.

## [Unreleased] - 2026-06-30 (Heavy simplification)

### Changed
- **Logging migrated to stdlib `log/slog`.** Deleted the custom `agent.Logger` (`logger.go`) and the `mergeFields`/`map[string]interface{}` call convention. `main.go` now installs a single JSON `slog` handler on stderr (`slog.SetDefault`), and all packages call `slog.Info/Error` directly. The `*Logger` field and constructor parameter were removed from `GatewayClient`, `OllamaClient`, `Loop`, `Server`, and `HTTPServer` — constructors are now `NewGatewayClient(baseURL)`, `NewOllamaClient()`, `NewLoop(cfg, ollama, gateway)`, `New(...)`/`NewHTTPServer(..., version)`. Log volume was cut substantially: per-step gateway chatter (request/accepted/rejected lines) is gone — failures now surface once, where the caller handles them.
- **gateway.go: collapsed the four near-identical lifecycle calls** (`StartJob`, `SubmitResult`, `FailJob`, `RequeueJob`) into a single `do(method, path, body)` helper that handles JSON marshalling, auth header, and `checkStatus`. Each method is now one line. Removed the unused `Token()` getter.
- **loop.go: deduped job bookkeeping.** `recordJobCompleted`/`recordJobFailed` now share `WorkerState.findProcessing` + `decrActive` (single-lock, no negative clamp duplication), `updateModels` builds models+families in one pass, and the shutdown-vs-error branching in `processJob` was extracted into `handleJobError`.
- **server: dropped the stored-but-unused `logger` field** from `Server` and `HTTPServer`.

### Removed
- **Deleted the dead `internal/tray` package.** It was never imported by `main.go` (the systray menu was not wired in) and its `openBrowser` was a no-op. Removing it dropped the `github.com/getlantern/systray` dependency and its seven `getlantern/*` transitive deps via `go mod tidy`.

### Notes
- Sentry crash reporting (`getsentry/sentry-go`) was intentionally kept; the init block was just tidied. Say the word if you'd rather drop it too.
- Non-test source shrank from ~1220 to ~960 lines. Behavior preserved except for the reduced log verbosity and the (already-inert) tray removal. All existing tests pass.

## [Unreleased] - 2026-06-30 (Remove periodic model refresh)

### Removed
- Removed the background `modelRefreshLoop` goroutine and the periodic `PATCH /api/v1/worker/models` push. The worker now reads its Ollama model list once at startup (registration + local `updateModels`) and serves only those models for its lifetime; pull/remove of Ollama models requires a worker restart to take effect. Deleted the now-dead `Loop.buildWorkerModels`, `GatewayClient.UpdateModels`, and the `refresh_interval` config field (default 300). Registration still reports the model list via `POST /api/v1/worker/register` (unchanged). Docs updated in `README.md`.

## [Unreleased] - 2026-06-30 (Ollama request cleanup)

### Changed
- Dropped the explicit `Stream: &stream` field (and its `stream := true` local) from `OllamaClient.Generate`'s `api.GenerateRequest`. `client.Generate` streams by default — the per-chunk callback fires identically whether `Stream` is `nil` or `true` — so the field was redundant. Matches the `maysam.go` reference program.

## [Unreleased] - 2026-06-29 (Ollama streaming deadlock fix)

### Fixed
- `OllamaClient.Generate` logged the entire accumulated `output` on every streamed chunk (`c.logger.Info(output)` inside the per-chunk callback). Because the logger writes to `os.Stderr`, this produced O(n²) output volume per generation, and when the worker's stderr is an un-drained pipe (systemd/Docker/launchd/parent process) the write blocked once the ~64KB pipe buffer filled — deadlocking the streaming callback so `Generate` never returned ("never gets the response"). The standalone `maysam.go` reference program never hit this because it prints small per-chunk text to stdout. Removed the per-chunk logging; chunks are now only accumulated, and the existing "generate finished" summary log remains. Also collapsed the empty `if err == nil {}` branch into a plain `if err != nil`.

## [Unreleased] - 2026-06-29 (Ollama streaming via official client)

### Changed
- `OllamaClient.Generate` now uses the official `github.com/ollama/ollama/api` client with streaming enabled (`Stream: true`) instead of hand-rolling an `http.Client` POST with `stream: false` + a single blocking `io.ReadAll` of the full body. With the buffered (non-streaming) request the worker would sit on the open connection waiting for the entire generation to be serialized in one shot, and on slower models the result was effectively never received / the call never closed. The official client invokes a per-chunk callback: we accumulate each `Response` chunk and capture the final chunk's `PromptEvalCount` / `EvalCount` token counts; the client closes the call automatically once `Done` is delivered. Context cancellation is distinguished from genuine Ollama errors (via `ctx.Err()`).
- `ListModels` and `IsHealthy` also moved off raw HTTP to the official client (`apiClient.List` / `apiClient.Heartbeat`). The manual `shortHttpClient` was removed entirely; these short metadata calls now bound themselves with a 10s `context.WithTimeout` instead of a client-level timeout.
- `OllamaClient` is now built via `api.ClientFromEnvironment()` (no more stored `baseURL` field or manual `url.Parse` / `api.NewClient`). The client targets `OLLAMA_HOST`; `main.go` exports the configured `ollama_url` / `-ollama` flag into `OLLAMA_HOST` before constructing it, so existing configuration still drives the connection. `NewOllamaClient` now takes only a `*Logger`.

### Dependencies
- Added `github.com/ollama/ollama` (`api` subpackage). This bumps the module's Go directive to 1.26.

## [Unreleased] - 2026-06-29 (Ollama timeout fix)

### Fixed
- `OllamaClient` used a single `http.Client{Timeout: 300s}` for all calls. When a large model takes longer than 5 minutes to load or generate, `Do()` fires `context deadline exceeded (Client.Timeout exceeded while awaiting headers)` and the job fails permanently. Since `Generate` already uses `http.NewRequestWithContext`, the caller's context is the only cancellation mechanism needed — no client-level timeout is correct here. Fixed by splitting into two clients: `httpClient` (no timeout, used for `Generate`) and `shortHttpClient` (10s timeout, used for `ListModels` and `IsHealthy`).

## [Unreleased] - 2026-06-29 (graceful shutdown / requeue)

### Added
- **Graceful shutdown with job requeueing**: when the worker process receives SIGINT/SIGTERM (Ctrl+C or `kill`), any job that is currently being generated by Ollama is reset to `pending` on the server so another worker can immediately pick it up, rather than being left in `running` state or marked `failed`.

**Server side (`vibe-earning/`):**
- `Job#requeue` AASM event: transitions `claimed` or `running` → `pending`, clears `worker` and `claimed_at`
- Route `POST /api/v1/worker/jobs/:id/requeue`
- `Api::V1::Worker::JobsController#requeue` action (validates state, fires `requeue!`)

**Worker side (`grid-worker/`):**
- `GatewayClient.FetchNextJob` now accepts a `context.Context` and uses `http.NewRequestWithContext` so a shutdown signal immediately unblocks any in-progress long-poll instead of waiting up to 60s for the client timeout
- `GatewayClient.RequeueJob(jobID)` — POSTs to the new requeue endpoint
- `Loop.wg` (`sync.WaitGroup`) tracks all active `processJob` goroutines
- `Loop.Shutdown()` — called from `main` after ctx cancel; blocks until every goroutine has either requeued or finished
- `processJob` distinguishes shutdown from genuine failure: if `ctx.Err() != nil` when Ollama or SubmitResult returns an error, it calls `RequeueJob` and logs `"Job: shutdown during generation — requeueing for another worker"` instead of `FailJob`
- `pollLoop` selects on `ctx.Done()` while waiting for a semaphore slot — if shutdown fires before a slot opens the fetched (claimed) job is requeued immediately
- `main.go`: calls `loop.Shutdown()` between ctx cancel and HTTP server shutdown

**New tests:**
- `TestFetchNextJob_ContextCancelled_ReturnsImmediately` — cancellation returns in <1s, not after timeout
- `TestRequeueJob_Success` / `TestRequeueJob_ServerError` — correct URL, method, error propagation
- `TestProcessJob_ShutdownDuringGeneration_RequeuesJob` — FailJob not called, result not posted
- `TestProcessJob_ShutdownAfterGeneration_SubmitsResult` — if Ollama already finished, result is still submitted (not discarded)

## [Unreleased] - 2026-06-29 (context propagation)

### Fixed
- `OllamaClient.Generate` was calling `httpClient.Post(...)` which ignores context entirely. If Ollama hangs (model loading, slow generation, network stall) the goroutine blocked silently for up to 300 seconds with no log output and no way to cancel — the call appeared to vanish between "Ollama: starting generate request" and the response log. Changed to `http.NewRequestWithContext` so the call is tied to the loop's context: a Ctrl+C or any context cancellation surfaces immediately as a real error, and Ollama hangs are now visible rather than silent.
- Context threaded all the way from `pollLoop(ctx)` → `processJob(ctx, job)` → `Generate(ctx, model, prompt)` so the full chain is cancellable.
- Removed duplicate "Ollama: sending generate request" log (content already covered by "Ollama: starting generate request"). Added "Ollama: waiting for response (model may be loading)" log between building the request and the blocking `Do()` call so it is clear exactly when we are blocked on Ollama.

## [Unreleased] - 2026-06-29 (polling fix)

### Fixed
- `pollLoop` was sleeping for `idle_poll_interval` seconds (default 60s) after every `FetchNextJob` call that returned no job. Because the gateway already long-polls for ~30s server-side, this created a worst-case ~90s gap between polls and up to 60s latency before picking up a new job. The client-side sleep is removed: after a 204 the goroutine re-polls immediately — the server hold is the only rate limiter needed.
- Worker token was accidentally logged in plain text via a debug line added during a linter pass (`Gateway: sending long-poll request` with `Authorization` field). That log line is removed.

### Removed
- `idle_poll_interval` config key and `--poll-interval` CLI flag — no longer meaningful with long-poll. Existing config files that still have `idle_poll_interval:` set are unaffected (YAML unmarshaling ignores unknown keys).

## [Unreleased] - 2026-06-29 (logging)

### Added
- Full step-by-step logging of every job lifecycle event across three layers:
  - **`loop.go` (processJob)**: `Job: starting` (with model, model_match, prompt_len), `Job: sending prompt to Ollama`, `Job: Ollama generation complete — posting result to server` (with token counts), `Job: completed successfully` / `Job: Ollama generate failed` / `Job: failed to start — aborting` / `Job: failed to post result to server`
  - **`gateway.go`**: before+after logs for every HTTP call — `Gateway: polling for next job`, `Gateway: no job available (204)`, `Gateway: job assigned` (job_id, model, model_match), `Gateway: marking job as started`, `Gateway: job marked running on server`, `Gateway: submitting result` (all token/timing fields), `Gateway: result accepted by server`, `Gateway: reporting job failure`, `Gateway: failure recorded on server`; all error paths log the HTTP error or non-2xx status
  - **`ollama.go`**: `Ollama: starting generate request`, `Ollama: response received, reading body` (status_code), `Ollama: generate finished` (input/output tokens, done flag, duration, output_len); error paths log `Ollama: non-200 status` (with body preview), `Ollama: failed to decode response JSON` (with 200-char body preview), `Ollama: error field set in response`
- `OllamaClient` now accepts a `*Logger` argument (`NewOllamaClient(url, logger)`) so all Ollama-layer logging uses the same structured logger as the rest of the agent

## [Unreleased] - 2026-06-29

### Fixed
- `processJob` did not call `gateway.FailJob` when `StartJob` returned an error, leaving the job permanently stuck in `claimed` state on the server. Now `FailJob` is called in that path so the server can transition the job to `failed` and it is not orphaned.

### Added
- `internal/agent/gateway_test.go`: 9 unit tests for `GatewayClient` — verifies `SubmitResult` sends correct POST body/URL/auth header and returns errors on non-2xx; covers `StartJob`, `FailJob`, `FetchNextJob` (204 / 200 parsing / capabilities body).
- `internal/agent/loop_test.go`: 7 end-to-end tests for `processJob` using `httptest.Server` mocks for both the gateway and Ollama:
  - Happy path: verifies result is POSTed to `/api/v1/worker/jobs/:id/result` with correct payload
  - Ollama failure: verifies `SubmitResult` is NOT called and `FailJob` IS called
  - `SubmitResult` server error: verifies `FailJob` is called on non-2xx from result endpoint
  - `StartJob` failure: verifies `FailJob` IS called, Ollama is NOT invoked, result NOT submitted (regression test for the bug above)
  - Local state counters validated for both success and failure paths

## [Unreleased] - 2026-06-28

### Fixed
- `pollLoop` was spinning in a tight loop when no job was available, consuming 100% CPU even at idle. Now sleeps for `idle_poll_interval` seconds (default: 60) between polls when the server returns no job, allowing the machine to remain usable.

### Added
- `idle_poll_interval` config key (YAML) — seconds to wait between polls when no job is available (default: 60)
- `--poll-interval` CLI flag — override idle poll interval at runtime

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
