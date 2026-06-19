package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"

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

	logger := agent.NewLogger()
	logger.Info("Grid Worker starting", map[string]interface{}{
		"version":     version,
		"platform":    runtime.GOOS + "/" + runtime.GOARCH,
		"ollama_url":  cfg.OllamaURL,
		"gateway_url": cfg.GatewayURL,
	})

	ollamaClient := agent.NewOllamaClient(cfg.OllamaURL)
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

	httpServer := server.NewHTTPServer(
		":3000",
		loop,
		ollamaClient,
		gatewayClient,
		logger,
		version,
	)

	go func() {
		if err := httpServer.Start(); err != nil {
			logger.Info("HTTP server stopped", map[string]interface{}{"reason": err.Error()})
		}
	}()

	logger.Info("Grid Worker running. Dashboard at http://localhost:3000")

	<-ctx.Done()
	logger.Info("Shutting down...")
	httpServer.Shutdown(context.Background())
}
