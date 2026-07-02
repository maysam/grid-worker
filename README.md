# grid-worker

Open-source worker agent for the [Vibe Earning](https://vibeearning.com) distributed LLM grid.
Run this on any machine with [Ollama](https://ollama.com) to earn credits for processing AI inference jobs.

> **This code is fully open source so you can verify exactly what runs on your machine before running it.**
> See the [Security & Privacy](#security--privacy) section for a plain-language breakdown.

---

## Table of Contents

- [What it does](#what-it-does)
- [Security & Privacy](#security--privacy)
- [Architecture](#architecture)
- [Building from Source](#building-from-source)
- [Configuration](#configuration)
- [Running](#running)
- [Local Dashboard](#local-dashboard)
- [System Tray](#system-tray)
- [Development Workflow](#development-workflow)
- [Contributing](#contributing)
- [License](#license)

---

## What it does

`grid-worker` is a single self-contained binary that:

1. Reads your local Ollama model list.
2. Registers with the Vibe Earning platform and gets a short-lived JWT.
3. Long-polls the platform API for inference jobs that match your models.
4. Passes each job's prompt to Ollama and streams the result back to the platform.
5. Earns you credits (1 credit per 1,000 output tokens, redeemable for cash).
6. Serves a local dashboard at `http://localhost:3000` so you can see status, models, and credit history.

No job data is ever stored on disk. Everything is in memory only for the duration of the inference call.

---

## Security & Privacy

This section is the reason this code is open source. Here is exactly what the agent sends over the network:

### What leaves your machine

| Data | When | Destination |
|------|------|-------------|
| Your **API key** | Once, at startup (registration) | `POST /api/v1/worker/register` |
| Your Ollama **model list** | Once, at registration | `POST /api/v1/worker/register` |
| Your machine **hostname** and OS/arch | At registration | `POST /api/v1/worker/register` |
| Agent **version** string | At registration | `POST /api/v1/worker/register` |
| **Job results** (generated text, token counts, duration) | After completing each job | `POST /api/v1/worker/jobs/{id}/result` |
| **Error messages** from Ollama | Only if a job fails | `POST /api/v1/worker/jobs/{id}/fail` |

### What stays on your machine

- The **prompt text** of each job is received from the platform and passed directly to Ollama. It is never written to disk and is discarded from memory as soon as Ollama returns a result.
- **No file system access** beyond reading `~/.grid-worker/config.yaml`.
- **No telemetry, analytics, or crash reporting** of any kind.
- **No inbound network connections** — the agent only makes outbound HTTP calls to your configured `gateway_url` and `ollama_url`.

### Authentication model

- Your **API key** is sent once to register the worker. The platform returns a **short-lived JWT** (24-hour expiry) that is used for all subsequent calls. If the agent is stopped and restarted it re-registers to get a fresh JWT.
- The JWT is kept in memory only; it is never written to disk.
- All communication to the platform uses **HTTPS**.
- Ollama communication is local HTTP (typically `http://localhost:11434`).

### What Ollama receives

Ollama runs entirely on your machine. The only data sent to Ollama is the prompt text from each job and the model name. Ollama does not communicate with the internet by default.

### Auditing

Every network call in this codebase is in [`internal/agent/gateway.go`](internal/agent/gateway.go) and [`internal/agent/ollama.go`](internal/agent/ollama.go). There are no other places where outbound HTTP requests are made. You can verify this with:

```bash
grep -rn "http\." internal/ cmd/
```

---

## Architecture

```
grid-worker/
├── cmd/grid-worker/
│   └── main.go                 # Entry point: config, registration, goroutine launch
│
└── internal/
    ├── agent/
    │   ├── config.go           # Load ~/.grid-worker/config.yaml + CLI flags
    │   ├── gateway.go          # All calls to the Vibe Earning platform API
    │   ├── logger.go           # Structured JSON logging to stderr
    │   ├── loop.go             # Job polling goroutines
    │   └── ollama.go           # Calls to local Ollama (list models, generate)
    │
    ├── server/
    │   ├── embed.go            # Embeds ui/ into the binary at compile time
    │   ├── handlers.go         # HTTP handlers for /api/status, /api/models, etc.
    │   ├── server.go           # net/http server on :3000
    │   └── ui/
    │       └── index.html      # Single-page dashboard (vanilla JS, no dependencies)
    │
    └── tray/
        └── tray.go             # System tray icon (green = online, red = offline)
```

### Data flow

```
Ollama (local)  ←──── ollama.go ────→  job prompt/result in memory
                                               │
Platform API ──── gateway.go ──→  register / poll / submit
                    ▲
                    │  JWT (memory only)
                    │
main.go ──→ loop.go ──→ goroutine per max_concurrent
                              │
                         processJob()
                         1. gateway.FetchNextJob()  → job arrives
                         2. ollama.Generate()       → result
                         3. gateway.SubmitResult()  → credits earned
```

### Long-poll details

`gateway.FetchNextJob()` issues a `GET /api/v1/worker/jobs/next` request with a 35-second client timeout. The server holds the connection open for up to 30 seconds:

- If a matching job arrives → response immediately with 200 + job payload
- If the 30-second window expires with no job → server returns 204, client retries immediately

This means the agent is always waiting for work with essentially zero idle CPU, and latency from job submission to a worker picking it up is typically < 1 second.

---

## Building from Source

### Prerequisites

- Go 1.21 or later (`go version`)
- A C compiler for system tray support on Linux/Windows (not needed on macOS)

### Quick build

```bash
git clone https://github.com/vibeearning/grid-worker
cd grid-worker
go build -o grid-worker ./cmd/grid-worker
```

### Build with version injection

```bash
VERSION=$(git describe --tags --always --dirty)
go build \
  -ldflags="-s -w -X main.version=${VERSION} -X main.commit=$(git rev-parse --short HEAD)" \
  -o grid-worker \
  ./cmd/grid-worker
```

### Cross-compile for other platforms

```bash
# Linux amd64
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o grid-worker-linux-amd64 ./cmd/grid-worker

# Linux arm64
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o grid-worker-linux-arm64 ./cmd/grid-worker

# macOS Apple Silicon
GOOS=darwin GOARCH=arm64 go build -o grid-worker-darwin-arm64 ./cmd/grid-worker

# Windows amd64
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o grid-worker.exe ./cmd/grid-worker
```

> Note: `CGO_ENABLED=0` disables the system tray on Linux/Windows cross-compiled builds.
> For a full tray-enabled Linux build you need a native build with a C compiler available.

### Using goreleaser (official release builds)

```bash
# Install goreleaser
brew install goreleaser/tap/goreleaser   # macOS
# or: go install github.com/goreleaser/goreleaser/v2@latest

# Dry-run (no publish)
goreleaser release --snapshot --clean

# Full release (requires GITHUB_TOKEN)
goreleaser release
```

---

## Configuration

The agent looks for `~/.grid-worker/config.yaml`. CLI flags override file values.

### Config file

```yaml
# ~/.grid-worker/config.yaml

# Required
api_key: vk_live_your_api_key_here

# Ollama endpoint (default: http://localhost:11434)
ollama_url: http://localhost:11434

# Platform gateway (default: https://vibeearning.com)
gateway_url: https://vibeearning.com

# Models to skip even if Ollama has them locally
exclude_models:
  - llama3:70b     # too slow on this machine
  - codellama:34b

# Accept jobs for any model, even ones not in your Ollama library
# (Ollama will attempt to pull the model — only useful if you have fast storage)
catch_all: false

# Max concurrent jobs (default: 1)
# Each concurrent job loads its model into memory, so raising this can exhaust
# RAM/VRAM and freeze the machine. Only raise it if you have memory to spare.
max_concurrent: 1

# Cap the Ollama context window per request (default: 8192; 0 = model default).
# The KV cache scales with this and is the main driver of memory use — leaving
# it at a model's large default (e.g. 40960 for qwen3) can push a 14B model past
# 30GB and swap a 32GB machine to death. Lower it if jobs still exhaust memory.
ollama_num_ctx: 8192

# If true, you'll receive jobs requesting any model in the same family
# e.g. having llama3:8b and serves_family: true means you also handle
# jobs requesting llama3:13b (you'll run them with llama3:8b)
serves_family: true
```

> **Note:** The model list is read once at startup and sent at registration.
> If you pull or remove Ollama models, restart the worker to pick up the change.

### CLI flags

| Flag | Default | Description |
|------|---------|-------------|
| `--api-key` | (required) | Your Vibe Earning API key |
| `--ollama` | `http://localhost:11434` | Ollama URL |
| `--gateway` | `https://vibeearning.com` | Platform gateway URL |

CLI flags take priority over the config file.

---

## Running

### Basic

```bash
./grid-worker --api-key=vk_live_xxxx
```

### With custom Ollama URL

```bash
./grid-worker --api-key=vk_live_xxxx --ollama=http://192.168.1.10:11434
```

### Against a self-hosted platform

```bash
./grid-worker --api-key=vk_live_xxxx --gateway=http://localhost:3000
```

### Startup output

```json
{"ts":"2026-06-18T10:00:00Z","level":"info","msg":"Grid Worker starting","version":"1.2.0","platform":"darwin/arm64","ollama_url":"http://localhost:11434","gateway_url":"https://vibeearning.com"}
{"ts":"2026-06-18T10:00:00Z","level":"info","msg":"Registered with gateway","worker_id":7}
{"ts":"2026-06-18T10:00:00Z","level":"info","msg":"Local dashboard starting","addr":":3000"}
{"ts":"2026-06-18T10:00:00Z","level":"info","msg":"Grid Worker running. Dashboard at http://localhost:3000"}
```

All log output goes to **stderr** in JSON format so it can be consumed by any log aggregator.

### As a systemd service (Linux)

```ini
# /etc/systemd/system/grid-worker.service
[Unit]
Description=Vibe Earning Grid Worker
After=network.target

[Service]
ExecStart=/usr/local/bin/grid-worker
Restart=on-failure
RestartSec=10s
# No tray in headless mode
Environment=DISPLAY=

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl enable --now grid-worker
sudo journalctl -fu grid-worker
```

---

## Local Dashboard

When running, the dashboard is available at **http://localhost:3000**.

It shows:
- **Status bar** — whether the agent is online, Ollama connectivity, gateway latency
- **Models** — which of your local Ollama models are registered with the grid
- **Credits** — your balance, USD value, recent credit history

The dashboard only talks to `localhost:3000` — it never communicates with the platform directly.
The source is in [`internal/server/ui/index.html`](internal/server/ui/index.html) — a single HTML file with no external dependencies or CDN calls.

---

## System Tray

On macOS and Linux (with a display), a tray icon appears:

- 🟢 **Green** — agent is online and polling for jobs
- 🔴 **Red** — agent is offline or disconnected from the platform

Menu items:
- **Open Dashboard** — opens `http://localhost:3000` in your browser
- **Toggle Online/Offline** — pause/resume job polling without stopping the process
- **Quit** — graceful shutdown

To run **without** the tray (e.g. headless server), the tray simply won't initialise if no display is available.

---

## Development Workflow

### Run tests

The test suite uses only the Go standard library — no external test framework required.
Tests spin up in-process `httptest.Server` instances to mock both the gateway and Ollama,
so no running services are needed.

```bash
# Run all tests
go test ./...

# Run with verbose output (shows each test name and pass/fail)
go test -v ./...

# Run only the agent package tests (gateway client + job loop)
go test -v ./internal/agent/...

# Run a specific test by name
go test -v -run TestProcessJob_HappyPath_ResultPostedToServer ./internal/agent/...

# Run all processJob tests
go test -v -run TestProcessJob ./internal/agent/...

# Run all gateway client tests
go test -v -run TestSubmitResult ./internal/agent/...
go test -v -run TestFetchNextJob ./internal/agent/...

# Run with race detector (recommended before submitting a PR)
go test -race ./...

# Show test coverage
go test -cover ./...

# Generate an HTML coverage report
go test -coverprofile=coverage.out ./... && go tool cover -html=coverage.out
```

#### What the tests cover

| File | Tests | What is verified |
|------|-------|-----------------|
| `internal/agent/gateway_test.go` | 9 | `SubmitResult` sends the correct POST body, URL, and auth header; returns errors on non-2xx; `StartJob` / `FailJob` correctness; `FetchNextJob` 204/200 parsing and capabilities body |
| `internal/agent/loop_test.go` | 7 | Full `processJob` lifecycle: happy path (result IS posted back), Ollama failure (fail endpoint called, result NOT posted), `SubmitResult` transient failure (retries until it succeeds, fail endpoint NOT called), `StartJob` failure (Ollama never called, fail endpoint called); local state counter assertions |

### Run locally against the dev platform

```bash
# In the vibe-earning Rails app directory:
rails server

# In grid-worker:
./grid-worker --api-key=vk_live_xxxx --gateway=http://localhost:3000 --ollama=http://localhost:11434
```

### Rebuild UI

The dashboard UI is a single HTML file embedded into the binary via `go:embed`. Edit
[`internal/server/ui/index.html`](internal/server/ui/index.html) and rebuild — no separate build step needed.

### Regenerate after changing gateway.go

If you add a new API call, add it to `internal/agent/gateway.go`. Follow the existing pattern:
1. Build the request with an `Authorization: Bearer <token>` header.
2. Check the status code explicitly.
3. Return a typed struct, not `map[string]interface{}`.

### Module path

The module is `github.com/vibeearning/grid-worker`. If you fork, update `go.mod` to your own path.

---

## Contributing

Pull requests are welcome. Please:

1. Keep the binary dependency-light — avoid adding large frameworks.
2. All outbound HTTP must go through `internal/agent/gateway.go` or `internal/agent/ollama.go` — never make HTTP calls from other packages.
3. No external analytics, telemetry, or network calls beyond those two files.
4. Run `go vet ./...` and `go test ./...` before submitting.
5. Update `CHANGELOG.md`.

For security disclosures, email security@vibeearning.com rather than opening a public issue.

---

## License

MIT — see [LICENSE](LICENSE).

The platform itself (the Rails app in `vibe-earning/`) is proprietary. Only this agent is open source.
