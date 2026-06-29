package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type OllamaClient struct {
	baseURL         string
	httpClient      *http.Client // no timeout — Generate relies on context for cancellation
	shortHttpClient *http.Client // short timeout for health/tags calls
	logger          *Logger
}

type OllamaModel struct {
	Name string `json:"name"`
}

type OllamaTagsResponse struct {
	Models []OllamaModel `json:"models"`
}

type OllamaGenerateRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	Stream bool   `json:"stream"`
}

type OllamaGenerateResponse struct {
	Model              string `json:"model"`
	Response           string `json:"response"`
	Done               bool   `json:"done"`
	PromptEvalCount    int    `json:"prompt_eval_count"`
	EvalCount          int    `json:"eval_count"`
	TotalDuration      int64  `json:"total_duration"`
	LoadDuration       int64  `json:"load_duration"`
	PromptEvalDuration int64  `json:"prompt_eval_duration"`
	EvalDuration       int64  `json:"eval_duration"`
	Error              string `json:"error"`
}

type GenerateResult struct {
	Output       string
	InputTokens  int
	OutputTokens int
	DurationMs   int
}

func NewOllamaClient(baseURL string, logger *Logger) *OllamaClient {
	return &OllamaClient{
		baseURL: baseURL,
		logger:  logger,
		httpClient: &http.Client{
			// No timeout: Generate uses http.NewRequestWithContext so the caller's
			// context is the only cancellation mechanism. A client-level timeout
			// would race against model load time and kill long but legitimate runs.
		},
		shortHttpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

func (c *OllamaClient) ListModels() ([]string, error) {
	resp, err := c.shortHttpClient.Get(c.baseURL + "/api/tags")
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	defer resp.Body.Close()

	var tagsResp OllamaTagsResponse
	if err := json.NewDecoder(resp.Body).Decode(&tagsResp); err != nil {
		return nil, fmt.Errorf("decode tags: %w", err)
	}

	names := make([]string, 0, len(tagsResp.Models))
	for _, m := range tagsResp.Models {
		names = append(names, m.Name)
	}
	return names, nil
}

func (c *OllamaClient) Generate(ctx context.Context, model, prompt string) (*GenerateResult, error) {
	start := time.Now()

	c.logger.Info("Ollama: starting generate request", map[string]interface{}{
		"model":      model,
		"prompt_len": len(prompt),
	})

	reqBody := OllamaGenerateRequest{
		Model:  model,
		Prompt: prompt,
		Stream: false,
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal generate request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/api/generate", bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("build generate request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	c.logger.Info("Ollama: waiting for response (model may be loading)", map[string]interface{}{
		"model": model,
		"url":   c.baseURL + "/api/generate",
	})

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		c.logger.Error("Ollama: generate request failed", map[string]interface{}{
			"model": model,
			"error": err.Error(),
		})
		return nil, fmt.Errorf("ollama generate: %w", err)
	}
	defer resp.Body.Close()

	c.logger.Info("Ollama: response received, reading body", map[string]interface{}{
		"model":       model,
		"status_code": resp.StatusCode,
	})

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		c.logger.Error("Ollama: failed to read response body", map[string]interface{}{
			"model": model,
			"error": err.Error(),
		})
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		c.logger.Error("Ollama: non-200 status", map[string]interface{}{
			"model":       model,
			"status_code": resp.StatusCode,
			"body":        string(bytes.TrimSpace(body)),
		})
		return nil, fmt.Errorf("generate: ollama returned %d: %s", resp.StatusCode, bytes.TrimSpace(body))
	}

	var genResp OllamaGenerateResponse
	if err := json.Unmarshal(body, &genResp); err != nil {
		c.logger.Error("Ollama: failed to decode response JSON", map[string]interface{}{
			"model":    model,
			"error":    err.Error(),
			"body_len": len(body),
			"body_preview": func() string {
				if len(body) > 200 {
					return string(body[:200]) + "…"
				}
				return string(body)
			}(),
		})
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if genResp.Error != "" {
		c.logger.Error("Ollama: error field set in response", map[string]interface{}{
			"model": model,
			"error": genResp.Error,
		})
		return nil, fmt.Errorf("generate: ollama error: %s", genResp.Error)
	}

	durationMs := int(time.Since(start).Milliseconds())

	c.logger.Info("Ollama: generate finished", map[string]interface{}{
		"model":        model,
		"input_tokens": genResp.PromptEvalCount,
		"output_tokens": genResp.EvalCount,
		"done":         genResp.Done,
		"duration_ms":  durationMs,
		"output_len":   len(genResp.Response),
	})

	return &GenerateResult{
		Output:       genResp.Response,
		InputTokens:  genResp.PromptEvalCount,
		OutputTokens: genResp.EvalCount,
		DurationMs:   durationMs,
	}, nil
}

func (c *OllamaClient) IsHealthy() bool {
	resp, err := c.shortHttpClient.Get(c.baseURL + "/api/tags")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
