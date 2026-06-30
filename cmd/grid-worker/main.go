package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/getsentry/sentry-go"
	"github.com/vibeearning/grid-worker/internal/agent"
	"github.com/vibeearning/grid-worker/internal/server"
)

var (
	version = "dev"
	commit  = "none"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))

	cfg, err := agent.LoadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load config: %v\n", err)
		os.Exit(1)
	}
	if cfg.APIKey == "" {
		fmt.Fprintln(os.Stderr, "Error: --api-key is required (or set api_key in ~/.grid-worker/config.yaml)")
		os.Exit(1)
	}

	if err := sentry.Init(sentry.ClientOptions{
		Dsn: "https://bdc6886efb1c77e57803e1ca5d327f34@o4507302177406976.ingest.de.sentry.io/4511643256946768",
	}); err != nil {
		slog.Error("sentry init failed", "error", err)
	}

	platform := runtime.GOOS + "/" + runtime.GOARCH
	slog.Info("grid worker starting", "version", version, "platform", platform,
		"ollama_url", cfg.OllamaURL, "gateway_url", cfg.GatewayURL)

	// The Ollama client targets OLLAMA_HOST; export the configured URL so the
	// -ollama flag / ollama_url YAML still drives the connection.
	os.Setenv("OLLAMA_HOST", cfg.OllamaURL)
	ollamaClient := agent.NewOllamaClient(cfg.OllamaNumCtx)
	gatewayClient := agent.NewGatewayClient(cfg.GatewayURL)

	localModels, err := ollamaClient.ListModels()
	if err != nil {
		slog.Error("cannot connect to ollama", "error", err)
		os.Exit(1)
	}

	workerModels := make([]agent.WorkerModel, 0, len(localModels))
	for _, m := range localModels {
		workerModels = append(workerModels, agent.WorkerModel{Name: m, ServesFamily: cfg.ServesFamily})
	}

	hostname, _ := os.Hostname()
	regResp, err := gatewayClient.Register(cfg.APIKey, agent.RegisterRequest{
		Name:         hostname,
		AgentVersion: version,
		Platform:     platform,
		Models:       workerModels,
		CatchAll:     cfg.CatchAll,
	})
	if err != nil {
		slog.Error("failed to register with gateway", "error", err)
		os.Exit(1)
	}
	slog.Info("registered with gateway", "worker_id", regResp.WorkerID)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	loop := agent.NewLoop(cfg, ollamaClient, gatewayClient)
	loop.Start(ctx)

	ln, dashboardPort, err := findFreePort(cfg.DashboardPort)
	if err != nil {
		slog.Error("could not bind dashboard port", "error", err)
		os.Exit(1)
	}

	httpServer := server.NewHTTPServer(loop, ollamaClient, gatewayClient, version)
	go func() {
		if err := httpServer.Serve(ln); err != nil {
			slog.Info("http server stopped", "reason", err)
		}
	}()

	slog.Info("grid worker running", "dashboard", fmt.Sprintf("http://localhost:%d", dashboardPort))

	<-ctx.Done()
	slog.Info("shutting down — waiting for in-flight jobs to requeue...")
	loop.Shutdown()
	httpServer.Shutdown(context.Background())
}

// findFreePort tries ports starting at preferred, incrementing up to 10 times,
// then falls back to an OS-assigned port.
func findFreePort(preferred int) (net.Listener, int, error) {
	for port := preferred; port < preferred+10; port++ {
		if ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port)); err == nil {
			return ln, port, nil
		}
	}
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		return nil, 0, err
	}
	return ln, ln.Addr().(*net.TCPAddr).Port, nil
}
