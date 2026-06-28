package agent

import (
	"context"
	"strings"
	"sync"
	"time"
)

const maxRecentJobs = 50

type JobStatus string

const (
	JobStatusProcessing JobStatus = "processing"
	JobStatusCompleted  JobStatus = "completed"
	JobStatusFailed     JobStatus = "failed"
)

type JobRecord struct {
	JobID        int        `json:"job_id"`
	Model        string     `json:"model"`
	Status       JobStatus  `json:"status"`
	StartedAt    time.Time  `json:"started_at"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
	InputTokens  int        `json:"input_tokens"`
	OutputTokens int        `json:"output_tokens"`
	DurationMs   int        `json:"duration_ms"`
	Error        string     `json:"error,omitempty"`
}

type StateSnapshot struct {
	Online          bool
	Models          []string
	Families        []string
	StartedAt       time.Time
	ActiveJobs      int
	JobsDone        int
	JobsFailed      int
	TokensGenerated int
}

type WorkerState struct {
	mu              sync.RWMutex
	online          bool
	models          []string
	families        []string
	startedAt       time.Time
	activeJobs      int
	jobsDone        int
	jobsFailed      int
	tokensGenerated int
	recentJobs      []JobRecord
}

type Loop struct {
	config  *Config
	ollama  *OllamaClient
	gateway *GatewayClient
	logger  *Logger
	state   *WorkerState
}

func NewLoop(cfg *Config, ollama *OllamaClient, gateway *GatewayClient, logger *Logger) *Loop {
	return &Loop{
		config:  cfg,
		ollama:  ollama,
		gateway: gateway,
		logger:  logger,
		state: &WorkerState{
			online:    true,
			startedAt: time.Now(),
		},
	}
}

func (l *Loop) Start(ctx context.Context) {
	models, err := l.ollama.ListModels()
	if err != nil {
		l.logger.Error("Failed to list Ollama models", map[string]interface{}{"error": err.Error()})
	} else {
		l.updateModels(models)
	}

	go l.modelRefreshLoop(ctx)

	sem := make(chan struct{}, l.config.MaxConcurrent)
	for i := 0; i < l.config.MaxConcurrent; i++ {
		go l.pollLoop(ctx, sem)
	}
}

func (l *Loop) pollLoop(ctx context.Context, sem chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		if !l.state.IsOnline() {
			time.Sleep(2 * time.Second)
			continue
		}

		l.state.mu.RLock()
		caps := CapabilitiesPayload{
			Models:   l.state.models,
			Families: l.state.families,
			CatchAll: l.config.CatchAll,
		}
		l.state.mu.RUnlock()

		job, err := l.gateway.FetchNextJob(caps)
		if err != nil {
			l.logger.Error("Fetch job error", map[string]interface{}{"error": err.Error()})
			time.Sleep(5 * time.Second)
			continue
		}

		if job == nil {
			continue
		}

		sem <- struct{}{}
		go func(j *JobAssignment) {
			defer func() { <-sem }()
			l.processJob(j)
		}(job)
	}
}

func (l *Loop) processJob(job *JobAssignment) {
	l.logger.Info("Processing job", map[string]interface{}{
		"job_id": job.JobID,
		"model":  job.Model,
	})

	l.recordJobStarted(job.JobID, job.Model)

	if err := l.gateway.StartJob(job.JobID); err != nil {
		l.logger.Error("Failed to mark job started — aborting job", map[string]interface{}{
			"job_id": job.JobID,
			"error":  err.Error(),
		})
		l.recordJobFailed(job.JobID, err.Error())
		return
	}

	result, err := l.ollama.Generate(job.Model, job.Prompt)
	if err != nil {
		l.logger.Error("Ollama generate failed", map[string]interface{}{
			"job_id": job.JobID,
			"error":  err.Error(),
		})
		l.recordJobFailed(job.JobID, err.Error())
		l.gateway.FailJob(job.JobID, err.Error())
		return
	}

	if err := l.gateway.SubmitResult(job.JobID, result, job.Model); err != nil {
		l.logger.Error("Failed to submit result", map[string]interface{}{
			"job_id": job.JobID,
			"error":  err.Error(),
		})
		l.recordJobFailed(job.JobID, err.Error())
		return
	}

	l.recordJobCompleted(job.JobID, result)

	l.logger.Info("Job completed", map[string]interface{}{
		"job_id":        job.JobID,
		"output_tokens": result.OutputTokens,
		"duration_ms":   result.DurationMs,
	})
}

func (l *Loop) modelRefreshLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(l.config.RefreshInterval) * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			models, err := l.ollama.ListModels()
			if err != nil {
				l.logger.Error("Model refresh failed", map[string]interface{}{"error": err.Error()})
				continue
			}
			l.updateModels(models)
			workerModels := l.buildWorkerModels(models)
			l.gateway.UpdateModels(workerModels)
		}
	}
}

func (l *Loop) updateModels(models []string) {
	filtered := make([]string, 0, len(models))
	for _, m := range models {
		if !l.isExcluded(m) {
			filtered = append(filtered, m)
		}
	}

	families := make([]string, 0)
	seen := map[string]bool{}
	for _, m := range filtered {
		family := strings.Split(m, ":")[0]
		if !seen[family] {
			seen[family] = true
			families = append(families, family)
		}
	}

	l.state.mu.Lock()
	l.state.models = filtered
	l.state.families = families
	l.state.mu.Unlock()
}

func (l *Loop) buildWorkerModels(models []string) []WorkerModel {
	result := make([]WorkerModel, 0)
	for _, m := range models {
		if !l.isExcluded(m) {
			result = append(result, WorkerModel{
				Name:         m,
				ServesFamily: l.config.ServesFamily,
			})
		}
	}
	return result
}

func (l *Loop) isExcluded(model string) bool {
	for _, exc := range l.config.ExcludeModels {
		if exc == model {
			return true
		}
	}
	return false
}

func (l *Loop) SetOnline(online bool) {
	l.state.mu.Lock()
	l.state.online = online
	l.state.mu.Unlock()
}

func (l *Loop) IsOnline() bool {
	return l.state.IsOnline()
}

func (s *WorkerState) IsOnline() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.online
}

func (l *Loop) Snapshot() StateSnapshot {
	l.state.mu.RLock()
	defer l.state.mu.RUnlock()
	modelsCopy := make([]string, len(l.state.models))
	copy(modelsCopy, l.state.models)
	return StateSnapshot{
		Online:          l.state.online,
		Models:          modelsCopy,
		Families:        l.state.families,
		StartedAt:       l.state.startedAt,
		ActiveJobs:      l.state.activeJobs,
		JobsDone:        l.state.jobsDone,
		JobsFailed:      l.state.jobsFailed,
		TokensGenerated: l.state.tokensGenerated,
	}
}

func (l *Loop) RecentJobs() []JobRecord {
	l.state.mu.RLock()
	defer l.state.mu.RUnlock()
	result := make([]JobRecord, len(l.state.recentJobs))
	copy(result, l.state.recentJobs)
	return result
}

func (l *Loop) recordJobStarted(jobID int, model string) {
	record := JobRecord{
		JobID:     jobID,
		Model:     model,
		Status:    JobStatusProcessing,
		StartedAt: time.Now(),
	}
	l.state.mu.Lock()
	l.state.activeJobs++
	l.state.recentJobs = append([]JobRecord{record}, l.state.recentJobs...)
	if len(l.state.recentJobs) > maxRecentJobs {
		l.state.recentJobs = l.state.recentJobs[:maxRecentJobs]
	}
	l.state.mu.Unlock()
}

func (l *Loop) recordJobCompleted(jobID int, result *GenerateResult) {
	now := time.Now()
	l.state.mu.Lock()
	l.state.activeJobs--
	if l.state.activeJobs < 0 {
		l.state.activeJobs = 0
	}
	l.state.jobsDone++
	l.state.tokensGenerated += result.OutputTokens
	for i := range l.state.recentJobs {
		if l.state.recentJobs[i].JobID == jobID && l.state.recentJobs[i].Status == JobStatusProcessing {
			l.state.recentJobs[i].Status = JobStatusCompleted
			l.state.recentJobs[i].CompletedAt = &now
			l.state.recentJobs[i].InputTokens = result.InputTokens
			l.state.recentJobs[i].OutputTokens = result.OutputTokens
			l.state.recentJobs[i].DurationMs = result.DurationMs
			break
		}
	}
	l.state.mu.Unlock()
}

func (l *Loop) recordJobFailed(jobID int, errMsg string) {
	now := time.Now()
	l.state.mu.Lock()
	l.state.activeJobs--
	if l.state.activeJobs < 0 {
		l.state.activeJobs = 0
	}
	l.state.jobsFailed++
	for i := range l.state.recentJobs {
		if l.state.recentJobs[i].JobID == jobID && l.state.recentJobs[i].Status == JobStatusProcessing {
			l.state.recentJobs[i].Status = JobStatusFailed
			l.state.recentJobs[i].CompletedAt = &now
			l.state.recentJobs[i].Error = errMsg
			break
		}
	}
	l.state.mu.Unlock()
}
