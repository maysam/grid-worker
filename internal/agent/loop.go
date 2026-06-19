package agent

import (
	"context"
	"strings"
	"sync"
	"time"
)

type WorkerState struct {
	mu       sync.RWMutex
	online   bool
	models   []string
	families []string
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
		state:   &WorkerState{online: true},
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

	if err := l.gateway.StartJob(job.JobID); err != nil {
		l.logger.Error("Failed to mark job started", map[string]interface{}{"error": err.Error()})
	}

	result, err := l.ollama.Generate(job.Model, job.Prompt)
	if err != nil {
		l.logger.Error("Ollama generate failed", map[string]interface{}{
			"job_id": job.JobID,
			"error":  err.Error(),
		})
		l.gateway.FailJob(job.JobID, err.Error())
		return
	}

	if err := l.gateway.SubmitResult(job.JobID, result, job.Model); err != nil {
		l.logger.Error("Failed to submit result", map[string]interface{}{
			"job_id": job.JobID,
			"error":  err.Error(),
		})
		return
	}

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
