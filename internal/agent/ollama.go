package agent

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/ollama/ollama/api"
)

// shortCallTimeout bounds quick metadata calls (tags / health) so they fail fast.
const shortCallTimeout = 10 * time.Second

type OllamaClient struct {
	apiClient *api.Client // Generate relies on the caller's context for cancellation
	numCtx    int         // caps num_ctx per request (0 = model default)
}

type GenerateResult struct {
	Output       string
	InputTokens  int
	OutputTokens int
	DurationMs   int
}

func NewOllamaClient(numCtx int) *OllamaClient {
	// Targets OLLAMA_HOST (default http://localhost:11434); main.go exports the
	// configured ollama_url / -ollama flag into OLLAMA_HOST before this runs.
	apiClient, err := api.ClientFromEnvironment()
	if err != nil {
		slog.Error("ollama: client init failed", "error", err)
	}
	return &OllamaClient{apiClient: apiClient, numCtx: numCtx}
}

func (c *OllamaClient) ListModels() ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), shortCallTimeout)
	defer cancel()

	resp, err := c.apiClient.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}

	names := make([]string, 0, len(resp.Models))
	for _, m := range resp.Models {
		names = append(names, m.Name)
	}
	return names, nil
}

func (c *OllamaClient) Generate(ctx context.Context, model, prompt string) (*GenerateResult, error) {
	start := time.Now()
	slog.Info("ollama: generating", "model", model, "prompt_len", len(prompt), "num_ctx", c.numCtx)

	req := &api.GenerateRequest{Model: model, Prompt: prompt}
	// Cap the context window to bound KV-cache memory and avoid swapping the
	// machine to death on large models. 0 leaves the model default untouched.
	if c.numCtx > 0 {
		req.Options = map[string]any{"num_ctx": c.numCtx}
	}

	// The client invokes the callback once per streamed chunk; we accumulate the
	// text and read token counts from the final chunk (Done). Do NOT log per chunk:
	// it produces O(n^2) output and can deadlock on an un-drained stderr pipe.
	var res GenerateResult
	err := c.apiClient.Generate(ctx, req, func(resp api.GenerateResponse) error {
		res.Output += resp.Response
		if resp.Done {
			res.InputTokens = resp.PromptEvalCount
			res.OutputTokens = resp.EvalCount
		}
		return nil
	})
	if err != nil {
		// ctx.Err() != nil means shutdown cancelled the stream, not an Ollama fault.
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ollama generate: %w", ctx.Err())
		}
		return nil, fmt.Errorf("ollama generate: %w", err)
	}

	res.DurationMs = int(time.Since(start).Milliseconds())
	slog.Info("ollama: done", "model", model,
		"input_tokens", res.InputTokens, "output_tokens", res.OutputTokens,
		"duration_ms", res.DurationMs, "output_len", len(res.Output))
	return &res, nil
}

func (c *OllamaClient) IsHealthy() bool {
	ctx, cancel := context.WithTimeout(context.Background(), shortCallTimeout)
	defer cancel()

	return c.apiClient.Heartbeat(ctx) == nil
}
