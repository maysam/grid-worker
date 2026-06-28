package server

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/vibeearning/grid-worker/internal/agent"
)

type StatusResponse struct {
	Online          bool      `json:"online"`
	OllamaOK        bool      `json:"ollama_ok"`
	Version         string    `json:"version"`
	StartedAt       time.Time `json:"started_at"`
	UptimeSeconds   int64     `json:"uptime_seconds"`
	ModelCount      int       `json:"model_count"`
	ActiveJobs      int       `json:"active_jobs"`
	JobsDone        int       `json:"jobs_done"`
	JobsFailed      int       `json:"jobs_failed"`
	TokensGenerated int       `json:"tokens_generated"`
}

type ActivityResponse struct {
	Jobs []agent.JobRecord `json:"jobs"`
}

type Server struct {
	loop    *agent.Loop
	ollama  *agent.OllamaClient
	gateway *agent.GatewayClient
	logger  *agent.Logger
	version string
}

func New(loop *agent.Loop, ollama *agent.OllamaClient, gateway *agent.GatewayClient, logger *agent.Logger, version string) *Server {
	return &Server{loop: loop, ollama: ollama, gateway: gateway, logger: logger, version: version}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/models", s.handleModels)
	mux.HandleFunc("/api/credits", s.handleCredits)
	mux.HandleFunc("/api/credits/payout", s.handlePayout)
	mux.HandleFunc("/api/activity", s.handleActivity)
	mux.HandleFunc("/api/toggle", s.handleToggle)
	mux.Handle("/", http.FileServer(http.FS(uiFS())))

	return corsMiddleware(mux)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	snap := s.loop.Snapshot()
	ollamaOK := s.ollama.IsHealthy()

	resp := StatusResponse{
		Online:          snap.Online,
		OllamaOK:        ollamaOK,
		Version:         s.version,
		StartedAt:       snap.StartedAt,
		UptimeSeconds:   int64(time.Since(snap.StartedAt).Seconds()),
		ModelCount:      len(snap.Models),
		ActiveJobs:      snap.ActiveJobs,
		JobsDone:        snap.JobsDone,
		JobsFailed:      snap.JobsFailed,
		TokensGenerated: snap.TokensGenerated,
	}

	writeJSON(w, resp)
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	models, err := s.ollama.ListModels()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, map[string]interface{}{
		"models": models,
	})
}

func (s *Server) handleCredits(w http.ResponseWriter, r *http.Request) {
	credits, err := s.gateway.GetCredits()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, credits)
}

func (s *Server) handlePayout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]string{"status": "payout_requested"})
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, ActivityResponse{Jobs: s.loop.RecentJobs()})
}

func (s *Server) handleToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	nowOnline := !s.loop.IsOnline()
	s.loop.SetOnline(nowOnline)
	writeJSON(w, map[string]bool{"online": nowOnline})
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "http://localhost:3000")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
