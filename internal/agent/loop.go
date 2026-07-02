package agent

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const maxRecentJobs = 50

// defaultResultRetryInterval is the wait between attempts to post a completed
// job's result back to the gateway. Generation is the expensive, unrepeatable
// part of a job — once it succeeds we must not give up on delivering the
// result just because the gateway is briefly unreachable.
const defaultResultRetryInterval = time.Minute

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
	config              *Config
	ollama              *OllamaClient
	gateway             *GatewayClient
	state               *WorkerState
	wg                  sync.WaitGroup
	resultRetryInterval time.Duration
}

func NewLoop(cfg *Config, ollama *OllamaClient, gateway *GatewayClient) *Loop {
	return &Loop{
		config:              cfg,
		ollama:              ollama,
		gateway:             gateway,
		state:               &WorkerState{online: true, startedAt: time.Now()},
		resultRetryInterval: defaultResultRetryInterval,
	}
}

// SetResultRetryInterval overrides the delay between result-submission
// retries (used in tests to avoid waiting out the production interval).
func (l *Loop) SetResultRetryInterval(d time.Duration) {
	l.resultRetryInterval = d
}

func (l *Loop) Start(ctx context.Context) {
	models, err := l.ollama.ListModels()
	if err != nil {
		slog.Error("failed to list ollama models", "error", err)
	} else {
		l.updateModels(models)
	}

	// Run MaxConcurrent workers, each processing one job at a time. This is the
	// only thing bounding concurrency: with the default of 1, exactly one model
	// generates at a time so we never load more models than the machine can hold.
	for i := 0; i < l.config.MaxConcurrent; i++ {
		l.wg.Add(1)
		go l.worker(ctx)
	}
}

// worker fetches and processes jobs sequentially until the context is cancelled.
func (l *Loop) worker(ctx context.Context) {
	defer l.wg.Done()
	for ctx.Err() == nil {
		if !l.state.IsOnline() {
			sleep(ctx, 2*time.Second)
			continue
		}

		job, err := l.gateway.FetchNextJob(ctx, l.capabilities())
		switch {
		case ctx.Err() != nil:
			return // shutdown
		case err != nil:
			slog.Error("fetch job error", "error", err)
			sleep(ctx, 5*time.Second)
		case job == nil:
			// The server long-polled for ~30s already; poll again immediately.
		default:
			l.processJob(ctx, job)
		}
	}
}

func (l *Loop) capabilities() CapabilitiesPayload {
	l.state.mu.RLock()
	defer l.state.mu.RUnlock()
	return CapabilitiesPayload{
		Models:   l.state.models,
		Families: l.state.families,
		CatchAll: l.config.CatchAll,
	}
}

// sleep waits for d or until ctx is cancelled, whichever comes first.
func sleep(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (l *Loop) processJob(ctx context.Context, job *JobAssignment) {
	slog.Info("job: starting", "job_id", job.JobID, "model", job.Model, "match", job.ModelMatch)
	l.recordJobStarted(job.JobID, job.Model)

	if err := l.gateway.StartJob(job.JobID); err != nil {
		slog.Error("job: start failed — aborting", "job_id", job.JobID, "error", err)
		l.recordJobFailed(job.JobID, err.Error())
		l.gateway.FailJob(job.JobID, err.Error())
		return
	}

	result, err := l.ollama.Generate(ctx, job.Model, job.Prompt)
	if err != nil {
		l.handleJobError(ctx, job.JobID, "generation", err)
		return
	}

	l.submitResult(job.JobID, result, job.Model)
}

// submitResult posts a completed job's result to the gateway. Generation
// already succeeded — the expensive, unrepeatable work is done — so a failure
// here (e.g. the gateway being briefly unreachable) must never fail the job.
// Instead it retries indefinitely, once per resultRetryInterval, until the
// result lands. It deliberately ignores shutdown: dropping a completed result
// would waste the generation that already ran, so this keeps trying even
// while Loop.Shutdown is waiting on it.
func (l *Loop) submitResult(jobID int, result *GenerateResult, model string) {
	for attempt := 1; ; attempt++ {
		err := l.gateway.SubmitResult(jobID, result, model)
		if err == nil {
			break
		}
		slog.Error("job: result submission failed — retrying",
			"job_id", jobID, "attempt", attempt, "retry_interval", l.resultRetryInterval, "error", err)
		time.Sleep(l.resultRetryInterval)
	}

	l.recordJobCompleted(jobID, result)
	slog.Info("job: completed", "job_id", jobID, "model", model,
		"input_tokens", result.InputTokens, "output_tokens", result.OutputTokens,
		"duration_ms", result.DurationMs)
}

// handleJobError requeues the job if the failure was caused by shutdown (so
// another worker can pick it up), otherwise marks it failed on the server.
// Only used for generation failures — a result-submission failure is handled
// by submitResult's retry loop instead, since that work already succeeded.
func (l *Loop) handleJobError(ctx context.Context, jobID int, phase string, err error) {
	if ctx.Err() != nil {
		slog.Info("job: shutdown during "+phase+" — requeueing", "job_id", jobID)
		l.recordJobFailed(jobID, "worker shutdown")
		l.gateway.RequeueJob(jobID)
		return
	}
	slog.Error("job: "+phase+" failed", "job_id", jobID, "error", err)
	l.recordJobFailed(jobID, err.Error())
	l.gateway.FailJob(jobID, err.Error())
}

func (l *Loop) updateModels(models []string) {
	filtered := make([]string, 0, len(models))
	families := make([]string, 0)
	seen := map[string]bool{}
	for _, m := range models {
		if l.isExcluded(m) {
			continue
		}
		filtered = append(filtered, m)
		if family := strings.Split(m, ":")[0]; !seen[family] {
			seen[family] = true
			families = append(families, family)
		}
	}

	l.state.mu.Lock()
	l.state.models = filtered
	l.state.families = families
	l.state.mu.Unlock()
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

func (l *Loop) IsOnline() bool { return l.state.IsOnline() }

func (s *WorkerState) IsOnline() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.online
}

// Shutdown waits for all workers to exit. Call it after cancelling the loop's
// context: each worker's in-flight Generate is interrupted, its job is requeued,
// and the worker then returns.
func (l *Loop) Shutdown() {
	slog.Info("waiting for in-flight jobs to requeue...")
	l.wg.Wait()
	slog.Info("all in-flight jobs handled — safe to exit")
}

func (l *Loop) Snapshot() StateSnapshot {
	l.state.mu.RLock()
	defer l.state.mu.RUnlock()
	return StateSnapshot{
		Online:          l.state.online,
		Models:          append([]string(nil), l.state.models...),
		Families:        append([]string(nil), l.state.families...),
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
	return append([]JobRecord(nil), l.state.recentJobs...)
}

func (l *Loop) recordJobStarted(jobID int, model string) {
	record := JobRecord{JobID: jobID, Model: model, Status: JobStatusProcessing, StartedAt: time.Now()}
	l.state.mu.Lock()
	defer l.state.mu.Unlock()
	l.state.activeJobs++
	l.state.recentJobs = append([]JobRecord{record}, l.state.recentJobs...)
	if len(l.state.recentJobs) > maxRecentJobs {
		l.state.recentJobs = l.state.recentJobs[:maxRecentJobs]
	}
}

func (l *Loop) recordJobCompleted(jobID int, result *GenerateResult) {
	now := time.Now()
	l.state.mu.Lock()
	defer l.state.mu.Unlock()
	l.decrActive()
	l.state.jobsDone++
	l.state.tokensGenerated += result.OutputTokens
	if r := l.state.findProcessing(jobID); r != nil {
		r.Status = JobStatusCompleted
		r.CompletedAt = &now
		r.InputTokens = result.InputTokens
		r.OutputTokens = result.OutputTokens
		r.DurationMs = result.DurationMs
	}
}

func (l *Loop) recordJobFailed(jobID int, errMsg string) {
	now := time.Now()
	l.state.mu.Lock()
	defer l.state.mu.Unlock()
	l.decrActive()
	l.state.jobsFailed++
	if r := l.state.findProcessing(jobID); r != nil {
		r.Status = JobStatusFailed
		r.CompletedAt = &now
		r.Error = errMsg
	}
}

// decrActive decrements the active-job counter without going negative.
// Caller must hold l.state.mu.
func (l *Loop) decrActive() {
	if l.state.activeJobs > 0 {
		l.state.activeJobs--
	}
}

// findProcessing returns the most recent still-processing record for jobID, or
// nil. Caller must hold the state lock.
func (s *WorkerState) findProcessing(jobID int) *JobRecord {
	for i := range s.recentJobs {
		if s.recentJobs[i].JobID == jobID && s.recentJobs[i].Status == JobStatusProcessing {
			return &s.recentJobs[i]
		}
	}
	return nil
}
