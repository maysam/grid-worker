package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

type GatewayClient struct {
	baseURL        string
	workerToken    string
	httpClient     *http.Client
	longPollClient *http.Client
	logger         *Logger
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

func NewGatewayClient(baseURL string, logger *Logger) *GatewayClient {
	return &GatewayClient{
		baseURL: baseURL,
		logger:  logger,
		httpClient: &http.Client{
			Timeout: 35 * time.Second,
		},
		// The gateway long-polls for ~30s before returning 204. The client
		// timeout must comfortably exceed that to allow for TLS handshake,
		// network latency, and any reverse proxy in front of the gateway.
		longPollClient: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

func (c *GatewayClient) Register(apiKey string, req RegisterRequest) (*RegisterResponse, error) {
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

	c.workerToken = regResp.WorkerToken
	return &regResp, nil
}

func (c *GatewayClient) UpdateModels(models []WorkerModel) error {
	payload := map[string]interface{}{"models": models}
	data, _ := json.Marshal(payload)

	httpReq, _ := http.NewRequest("PATCH", c.baseURL+"/api/v1/worker/models", bytes.NewReader(data))
	httpReq.Header.Set("Authorization", "Bearer "+c.workerToken)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("update models: %w", err)
	}
	return checkStatus(resp, "update models")
}

func (c *GatewayClient) FetchNextJob(caps CapabilitiesPayload) (*JobAssignment, error) {
	data, _ := json.Marshal(caps)

	httpReq, _ := http.NewRequest("GET", c.baseURL+"/api/v1/worker/jobs/next", bytes.NewReader(data))
	httpReq.Header.Set("Authorization", "Bearer "+c.workerToken)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.longPollClient.Do(httpReq)
	if err != nil {
		// A timeout simply means the long-poll window elapsed with no job
		// assigned. Treat it like a 204 (no job) so the loop re-polls
		// quietly instead of logging an error and backing off.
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

	return &job, nil
}

func (c *GatewayClient) StartJob(jobID int) error {
	url := fmt.Sprintf("%s/api/v1/worker/jobs/%d/start", c.baseURL, jobID)
	httpReq, _ := http.NewRequest("PATCH", url, nil)
	httpReq.Header.Set("Authorization", "Bearer "+c.workerToken)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	return checkStatus(resp, "start job")
}

func (c *GatewayClient) SubmitResult(jobID int, result *GenerateResult, modelUsed string) error {
	payload := ResultPayload{
		Output:       result.Output,
		InputTokens:  result.InputTokens,
		OutputTokens: result.OutputTokens,
		DurationMs:   result.DurationMs,
		ModelUsed:    modelUsed,
	}
	data, _ := json.Marshal(payload)

	url := fmt.Sprintf("%s/api/v1/worker/jobs/%d/result", c.baseURL, jobID)
	httpReq, _ := http.NewRequest("POST", url, bytes.NewReader(data))
	httpReq.Header.Set("Authorization", "Bearer "+c.workerToken)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	return checkStatus(resp, "submit result")
}

func (c *GatewayClient) FailJob(jobID int, errMsg string) error {
	payload := map[string]string{"error": errMsg}
	data, _ := json.Marshal(payload)

	url := fmt.Sprintf("%s/api/v1/worker/jobs/%d/fail", c.baseURL, jobID)
	httpReq, _ := http.NewRequest("POST", url, bytes.NewReader(data))
	httpReq.Header.Set("Authorization", "Bearer "+c.workerToken)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	return checkStatus(resp, "fail job")
}

func (c *GatewayClient) GetCredits() (map[string]interface{}, error) {
	httpReq, _ := http.NewRequest("GET", c.baseURL+"/api/v1/worker/credits", nil)
	httpReq.Header.Set("Authorization", "Bearer "+c.workerToken)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	return result, nil
}

func (c *GatewayClient) SetToken(token string) {
	c.workerToken = token
}

func (c *GatewayClient) Token() string {
	return c.workerToken
}

// checkStatus reads the response body, closes it, and returns an error if the
// status code is not in the 2xx range. This prevents callers from silently
// ignoring 4xx/5xx responses.
func checkStatus(resp *http.Response, op string) error {
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(resp.Body)
	return fmt.Errorf("%s: unexpected status %d: %s", op, resp.StatusCode, bytes.TrimSpace(body))
}
