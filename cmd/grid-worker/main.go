package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"log"

  "github.com/getsentry/sentry-go"
	"github.com/vibeearning/grid-worker/internal/agent"
	"github.com/vibeearning/grid-worker/internal/server"
)

var (
	version = "dev"
	commit  = "none"
)

func main() {
	cfg, err := agent.LoadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load config: %v\n", err)
		os.Exit(1)
	}

	if cfg.APIKey == "" {
		fmt.Fprintln(os.Stderr, "Error: --api-key is required (or set api_key in ~/.grid-worker/config.yaml)")
		os.Exit(1)
	}

	sentry_err := sentry.Init(sentry.ClientOptions{
    Dsn: "https://bdc6886efb1c77e57803e1ca5d327f34@o4507302177406976.ingest.de.sentry.io/4511643256946768",
  })
  if sentry_err != nil {
    log.Fatalf("sentry.Init: %s", sentry_err)
  }

	logger := agent.NewLogger()
	logger.Info("Grid Worker starting", map[string]interface{}{
		"version":     version,
		"platform":    runtime.GOOS + "/" + runtime.GOARCH,
		"ollama_url":  cfg.OllamaURL,
		"gateway_url": cfg.GatewayURL,
	})

	ollamaClient := agent.NewOllamaClient(cfg.OllamaURL, logger)
	gatewayClient := agent.NewGatewayClient(cfg.GatewayURL, logger)

	localModels, err := ollamaClient.ListModels()
	if err != nil {
		logger.Error("Cannot connect to Ollama", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}

	workerModels := make([]agent.WorkerModel, 0, len(localModels))
	for _, m := range localModels {
		workerModels = append(workerModels, agent.WorkerModel{
			Name:         m,
			ServesFamily: cfg.ServesFamily,
		})
	}

	hostname, _ := os.Hostname()
	regReq := agent.RegisterRequest{
		Name:         hostname,
		AgentVersion: version,
		Platform:     runtime.GOOS + "/" + runtime.GOARCH,
		Models:       workerModels,
		CatchAll:     cfg.CatchAll,
	}

	regResp, err := gatewayClient.Register(cfg.APIKey, regReq)
	if err != nil {
		logger.Error("Failed to register with gateway", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}

	logger.Info("Registered with gateway", map[string]interface{}{
		"worker_id": regResp.WorkerID,
	})

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	loop := agent.NewLoop(cfg, ollamaClient, gatewayClient, logger)
	loop.Start(ctx)

	ln, dashboardPort, err := findFreePort(cfg.DashboardPort)
	if err != nil {
		logger.Error("Could not bind dashboard port", map[string]interface{}{"error": err.Error()})
		os.Exit(1)
	}

	httpServer := server.NewHTTPServer(loop, ollamaClient, gatewayClient, logger, version)

	go func() {
		if err := httpServer.Serve(ln); err != nil {
			logger.Info("HTTP server stopped", map[string]interface{}{"reason": err.Error()})
		}
	}()

	logger.Info("Grid Worker running", map[string]interface{}{
		"dashboard": fmt.Sprintf("http://localhost:%d", dashboardPort),
	})

	<-ctx.Done()
	logger.Info("Shutting down — waiting for in-flight jobs to requeue...")
	loop.Shutdown()
	httpServer.Shutdown(context.Background())
}

// findFreePort tries ports starting at preferred, incrementing up to 10 times.
// Falls back to an OS-assigned port if all attempts fail.
func findFreePort(preferred int) (net.Listener, int, error) {
	for port := preferred; port < preferred+10; port++ {
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err == nil {
			return ln, port, nil
		}
	}
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		return nil, 0, err
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port
	return ln, actualPort, nil
}
