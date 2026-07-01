package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"
)

type GatewayClient struct {
	baseURL string
	// apiKey authenticates every worker call. It is the same key used to
	// register: worker endpoints now accept a worker-bound API key directly
	// (there is no separate JWT).
	apiKey         string
	httpClient     *http.Client
	longPollClient *http.Client
}

type WorkerModel struct {
	Name         string `json:"name"`
	ServesFamily bool   `json:"serves_family"`
}

type RegisterRequest struct {
	Name         string        `json:"name"`
	AgentVersion string        `json:"agent_version"`
	Platform     string        `json:"platform"`
	Models       []WorkerModel `json:"models"`
	CatchAll     bool          `json:"catch_all"`
}

type RegisterResponse struct {
	// WorkerToken echoes the worker-bound API key; we already hold it (it is the
	// key we registered with), so it is informational only.
	WorkerToken string `json:"worker_token"`
	WorkerID    int    `json:"worker_id"`
}

type JobAssignment struct {
	JobID       int    `json:"job_id"`
	Model       string `json:"model"`
	ModelFamily string `json:"model_family"`
	ModelMatch  string `json:"model_match"`
	Prompt      string `json:"prompt"`
}

type ResultPayload struct {
	Output       string `json:"output"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	DurationMs   int    `json:"duration_ms"`
	ModelUsed    string `json:"model_used"`
}

type CapabilitiesPayload struct {
	Models   []string `json:"models"`
	Families []string `json:"families"`
	CatchAll bool     `json:"catch_all"`
}

func NewGatewayClient(baseURL string) *GatewayClient {
	return &GatewayClient{
		baseURL:    baseURL,
		httpClient: &http.Client{Timeout: 35 * time.Second},
		// The gateway long-polls for ~30s before returning 204, so this timeout
		// must comfortably exceed that (TLS handshake, latency, reverse proxy).
		longPollClient: &http.Client{Timeout: 60 * time.Second},
	}
}

// do issues an authenticated request with an optional JSON body and verifies a
// 2xx response. It centralises the boilerplate shared by every lifecycle call.
func (c *GatewayClient) do(method, path string, body any) error {
	var reader io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		reader = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, c.baseURL+path, reader)
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	return checkStatus(resp, method+" "+path)
}

func (c *GatewayClient) Register(apiKey string, req RegisterRequest) (*RegisterResponse, error) {
	// The registration key becomes the credential for every subsequent worker
	// call (the gateway binds it to this worker).
	c.apiKey = apiKey
	data, _ := json.Marshal(req)
	httpReq, _ := http.NewRequest("POST", c.baseURL+"/api/v1/worker/register", bytes.NewReader(data))
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("register: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 201 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("register failed %d: %s", resp.StatusCode, body)
	}

	var regResp RegisterResponse
	if err := json.NewDecoder(resp.Body).Decode(&regResp); err != nil {
		return nil, fmt.Errorf("decode register response: %w", err)
	}
	return &regResp, nil
}

func (c *GatewayClient) FetchNextJob(ctx context.Context, caps CapabilitiesPayload) (*JobAssignment, error) {
	data, _ := json.Marshal(caps)
	httpReq, _ := http.NewRequestWithContext(ctx, "GET", c.baseURL+"/api/v1/worker/jobs/next", bytes.NewReader(data))
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.longPollClient.Do(httpReq)
	if err != nil {
		// Shutdown: exit cleanly. Timeout: the long-poll window elapsed with no
		// job assigned — treat like a 204 so the loop re-polls quietly.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, nil
		}
		return nil, fmt.Errorf("fetch next job: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 204 {
		return nil, nil
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("fetch job failed %d: %s", resp.StatusCode, body)
	}

	var job JobAssignment
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		return nil, fmt.Errorf("decode job: %w", err)
	}
	slog.Info("job assigned", "job_id", job.JobID, "model", job.Model, "match", job.ModelMatch)
	return &job, nil
}

func (c *GatewayClient) StartJob(jobID int) error {
	return c.do("PATCH", fmt.Sprintf("/api/v1/worker/jobs/%d/start", jobID), nil)
}

func (c *GatewayClient) SubmitResult(jobID int, result *GenerateResult, modelUsed string) error {
	return c.do("POST", fmt.Sprintf("/api/v1/worker/jobs/%d/result", jobID), ResultPayload{
		Output:       result.Output,
		InputTokens:  result.InputTokens,
		OutputTokens: result.OutputTokens,
		DurationMs:   result.DurationMs,
		ModelUsed:    modelUsed,
	})
}

func (c *GatewayClient) FailJob(jobID int, errMsg string) error {
	return c.do("POST", fmt.Sprintf("/api/v1/worker/jobs/%d/fail", jobID), map[string]string{"error": errMsg})
}

func (c *GatewayClient) RequeueJob(jobID int) error {
	return c.do("POST", fmt.Sprintf("/api/v1/worker/jobs/%d/requeue", jobID), nil)
}

func (c *GatewayClient) GetCredits() (map[string]any, error) {
	httpReq, _ := http.NewRequest("GET", c.baseURL+"/api/v1/worker/credits", nil)
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	return result, nil
}

// SetAPIKey overrides the credential used for worker calls (used in tests).
func (c *GatewayClient) SetAPIKey(key string) { c.apiKey = key }

// checkStatus reads and closes the body, returning an error for any non-2xx
// status so callers never silently ignore a 4xx/5xx response.
func checkStatus(resp *http.Response, op string) error {
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(resp.Body)
	return fmt.Errorf("%s: unexpected status %d: %s", op, resp.StatusCode, bytes.TrimSpace(body))
}
