package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestGateway(t *testing.T, handler http.Handler) (*GatewayClient, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	gw := NewGatewayClient(srv.URL)
	gw.SetAPIKey("test-worker-token")
	return gw, srv
}

// ─── SubmitResult ────────────────────────────────────────────────────────────

func TestSubmitResult_Success(t *testing.T) {
	var receivedBody []byte
	var receivedAuth string
	var receivedMethod string
	var receivedPath string

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedMethod = r.Method
		receivedPath = r.URL.Path
		receivedAuth = r.Header.Get("Authorization")
		receivedBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"accepted"}`))
	})

	gw, _ := newTestGateway(t, handler)
	result := &GenerateResult{
		Output:       "The answer is 42.",
		InputTokens:  12,
		OutputTokens: 6,
		DurationMs:   1420,
	}

	err := gw.SubmitResult(99, result, "llama3:8b")
	if err != nil {
		t.Fatalf("SubmitResult returned unexpected error: %v", err)
	}
	if receivedMethod != "POST" {
		t.Errorf("expected POST, got %s", receivedMethod)
	}
	if receivedPath != "/api/v1/worker/jobs/99/result" {
		t.Errorf("unexpected path: %s", receivedPath)
	}
	if receivedAuth != "Bearer test-worker-token" {
		t.Errorf("unexpected Authorization header: %s", receivedAuth)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(receivedBody, &payload); err != nil {
		t.Fatalf("server received non-JSON body: %v", err)
	}
	if payload["output"] != "The answer is 42." {
		t.Errorf("unexpected output field: %v", payload["output"])
	}
	if payload["input_tokens"].(float64) != 12 {
		t.Errorf("unexpected input_tokens: %v", payload["input_tokens"])
	}
	if payload["output_tokens"].(float64) != 6 {
		t.Errorf("unexpected output_tokens: %v", payload["output_tokens"])
	}
	if payload["duration_ms"].(float64) != 1420 {
		t.Errorf("unexpected duration_ms: %v", payload["duration_ms"])
	}
	if payload["model_used"] != "llama3:8b" {
		t.Errorf("unexpected model_used: %v", payload["model_used"])
	}
}

func TestSubmitResult_ServerError(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"error":"Invalid state"}`))
	})

	gw, _ := newTestGateway(t, handler)
	result := &GenerateResult{Output: "text", InputTokens: 1, OutputTokens: 1, DurationMs: 100}

	err := gw.SubmitResult(1, result, "llama3:8b")
	if err == nil {
		t.Fatal("expected error from server 422, got nil")
	}
	if !strings.Contains(err.Error(), "422") {
		t.Errorf("error should mention status 422, got: %v", err)
	}
}

func TestSubmitResult_NetworkError(t *testing.T) {
	gw := NewGatewayClient("http://127.0.0.1:1")
	gw.SetAPIKey("tok")
	result := &GenerateResult{Output: "x", InputTokens: 1, OutputTokens: 1, DurationMs: 10}

	err := gw.SubmitResult(1, result, "llama3:8b")
	if err == nil {
		t.Fatal("expected network error, got nil")
	}
}

// ─── StartJob ────────────────────────────────────────────────────────────────

func TestStartJob_Success(t *testing.T) {
	var receivedMethod, receivedPath string

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedMethod = r.Method
		receivedPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"running"}`))
	})

	gw, _ := newTestGateway(t, handler)
	if err := gw.StartJob(42); err != nil {
		t.Fatalf("StartJob returned unexpected error: %v", err)
	}
	if receivedMethod != "PATCH" {
		t.Errorf("expected PATCH, got %s", receivedMethod)
	}
	if receivedPath != "/api/v1/worker/jobs/42/start" {
		t.Errorf("unexpected path: %s", receivedPath)
	}
}

func TestStartJob_ServerError(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"error":"Invalid state"}`))
	})

	gw, _ := newTestGateway(t, handler)
	err := gw.StartJob(42)
	if err == nil {
		t.Fatal("expected error from 422 response, got nil")
	}
}

// ─── FailJob ─────────────────────────────────────────────────────────────────

func TestFailJob_SendsErrorPayload(t *testing.T) {
	var receivedBody []byte

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"failed"}`))
	})

	gw, _ := newTestGateway(t, handler)
	if err := gw.FailJob(7, "Ollama timeout"); err != nil {
		t.Fatalf("FailJob returned unexpected error: %v", err)
	}

	var payload map[string]string
	if err := json.Unmarshal(receivedBody, &payload); err != nil {
		t.Fatalf("server received non-JSON body: %v", err)
	}
	if payload["error"] != "Ollama timeout" {
		t.Errorf("unexpected error field: %q", payload["error"])
	}
}

// ─── FetchNextJob ─────────────────────────────────────────────────────────────

func TestFetchNextJob_Returns204_NoJob(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	gw, _ := newTestGateway(t, handler)
	job, err := gw.FetchNextJob(context.Background(), CapabilitiesPayload{Models: []string{"llama3:8b"}})
	if err != nil {
		t.Fatalf("expected no error on 204, got: %v", err)
	}
	if job != nil {
		t.Errorf("expected nil job on 204, got: %+v", job)
	}
}

func TestFetchNextJob_Returns200_ParsesAssignment(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"job_id":55,"model":"llama3:8b","model_family":"llama3","model_match":"exact","prompt":"What is 6*7?"}`))
	})

	gw, _ := newTestGateway(t, handler)
	job, err := gw.FetchNextJob(context.Background(), CapabilitiesPayload{Models: []string{"llama3:8b"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if job == nil {
		t.Fatal("expected job assignment, got nil")
	}
	if job.JobID != 55 {
		t.Errorf("expected JobID 55, got %d", job.JobID)
	}
	if job.Model != "llama3:8b" {
		t.Errorf("expected model llama3:8b, got %s", job.Model)
	}
	if job.Prompt != "What is 6*7?" {
		t.Errorf("unexpected prompt: %s", job.Prompt)
	}
}

func TestFetchNextJob_SendsCapabilitiesInBody(t *testing.T) {
	var receivedBody []byte

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	})

	gw, _ := newTestGateway(t, handler)
	caps := CapabilitiesPayload{
		Models:   []string{"llama3:8b", "mistral:7b"},
		Families: []string{"llama3", "mistral"},
		CatchAll: false,
	}
	gw.FetchNextJob(context.Background(), caps)

	var sentCaps map[string]interface{}
	if err := json.Unmarshal(receivedBody, &sentCaps); err != nil {
		t.Fatalf("server received non-JSON capabilities body: %v", err)
	}
	models, ok := sentCaps["models"].([]interface{})
	if !ok || len(models) != 2 {
		t.Errorf("expected 2 models in capabilities, got: %v", sentCaps["models"])
	}
}

func TestFetchNextJob_ContextCancelled_ReturnsImmediately(t *testing.T) {
	// Server that hangs for 5s (simulates long-poll in progress)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
		w.WriteHeader(http.StatusNoContent)
	})

	gw, _ := newTestGateway(t, handler)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled

	start := time.Now()
	_, err := gw.FetchNextJob(ctx, CapabilitiesPayload{})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected context error, got nil")
	}
	if elapsed > time.Second {
		t.Errorf("expected near-immediate return on cancelled context, took %v", elapsed)
	}
}

// ─── RequeueJob ───────────────────────────────────────────────────────────────

func TestRequeueJob_Success(t *testing.T) {
	var receivedMethod, receivedPath string

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedMethod = r.Method
		receivedPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"pending"}`))
	})

	gw, _ := newTestGateway(t, handler)
	if err := gw.RequeueJob(77); err != nil {
		t.Fatalf("RequeueJob returned unexpected error: %v", err)
	}
	if receivedMethod != "POST" {
		t.Errorf("expected POST, got %s", receivedMethod)
	}
	if receivedPath != "/api/v1/worker/jobs/77/requeue" {
		t.Errorf("unexpected path: %s", receivedPath)
	}
}

func TestRequeueJob_ServerError(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"error":"Invalid state"}`))
	})

	gw, _ := newTestGateway(t, handler)
	err := gw.RequeueJob(77)
	if err == nil {
		t.Fatal("expected error on 422 response, got nil")
	}
}
