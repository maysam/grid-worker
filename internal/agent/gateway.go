package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type GatewayClient struct {
	baseURL     string
	workerToken string
	httpClient  *http.Client
	logger      *Logger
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
	resp.Body.Close()
	return nil
}

func (c *GatewayClient) FetchNextJob(caps CapabilitiesPayload) (*JobAssignment, error) {
	httpClient := &http.Client{Timeout: 35 * time.Second}
	data, _ := json.Marshal(caps)

	httpReq, _ := http.NewRequest("GET", c.baseURL+"/api/v1/worker/jobs/next", bytes.NewReader(data))
	httpReq.Header.Set("Authorization", "Bearer "+c.workerToken)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(httpReq)
	if err != nil {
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
	resp.Body.Close()
	return nil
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
	resp.Body.Close()
	return nil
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
	resp.Body.Close()
	return nil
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
