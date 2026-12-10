// Package jobs runs simulated pipeline jobs and streams their events.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	redissse "github.com/alexferl/zerohttp-contrib/sse/redis"
	"github.com/alexferl/zerohttp/httpx"
	"github.com/alexferl/zerohttp/metrics"
	zsse "github.com/alexferl/zerohttp/sse"

	"github.com/alexferl/zerohttp-example-jobs/internal/store"
	"github.com/redis/go-redis/v9"
)

// ErrFinished is returned when a job is already in a terminal state.
var ErrFinished = errors.New("jobs: job already finished")

// Config configures the jobs service.
type Config struct {
	RedisAddr     string
	RedisPassword string
	RedisDB       int

	ChannelPrefix string
	StreamKey     string
	StreamMaxLen  int64

	StepDelay time.Duration

	// Metrics, if set, is shared with the broadcaster. Replayer metrics are
	// deliberately omitted because they would create a series per job ID.
	Metrics metrics.Registry

	// OnError receives asynchronous publish, store, and decode errors.
	OnError func(error)
}

// Service owns the Redis client, the SSE broadcaster, and in-process workers.
type Service struct {
	client      *redis.Client
	broadcaster *redissse.Broadcaster
	store       store.Store
	cfg         Config

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New connects to Redis, starts the broadcaster, and returns a jobs service.
func New(ctx context.Context, cfg Config) (*Service, error) {
	client := redis.NewClient(&redis.Options{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
		DB:       cfg.RedisDB,
	})

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis: %w", err)
	}

	svcCtx, svcCancel := context.WithCancel(context.Background())
	svc := &Service{
		client: client,
		store:  store.NewRedis(client),
		cfg:    cfg,
		ctx:    svcCtx,
		cancel: svcCancel,
	}
	svc.broadcaster = redissse.New(client, redissse.Config{
		ChannelPrefix: cfg.ChannelPrefix,
		Metrics:       cfg.Metrics,
		OnError:       svc.report,
	})
	return svc, nil
}

// Ping reports whether Redis is reachable.
func (s *Service) Ping(ctx context.Context) error {
	return s.store.Ping(ctx)
}

// Create persists and starts a job. steps must be positive; failAt is
// zero-based on no failure or the 1-based step that should fail.
func (s *Service) Create(ctx context.Context, name string, steps, failAt int) (store.Job, error) {
	job := store.Job{
		ID:        store.NewID(),
		Name:      name,
		Status:    store.StatusQueued,
		Steps:     steps,
		CreatedAt: time.Now().UTC(),
	}
	if err := s.store.CreateJob(ctx, job); err != nil {
		return store.Job{}, err
	}

	s.emit(job.ID, "status", statusEvent{
		Status: job.Status,
		At:     job.CreatedAt,
	})
	s.wg.Add(1)
	go s.run(job, failAt)
	return job, nil
}

// Get returns a job by ID.
func (s *Service) Get(ctx context.Context, id string) (store.Job, error) {
	return s.store.JobByID(ctx, id)
}

// List returns jobs newest first.
func (s *Service) List(ctx context.Context, limit int) ([]store.Job, error) {
	return s.store.ListJobs(ctx, limit)
}

// Cancel requests cancellation. The worker observes the request through Redis,
// so this also works when it runs on another replica.
func (s *Service) Cancel(ctx context.Context, id string) (store.Job, error) {
	job, err := s.store.JobByID(ctx, id)
	if err != nil {
		return store.Job{}, err
	}
	if job.Status.Terminal() {
		return job, ErrFinished
	}
	if err := s.store.RequestCancel(ctx, id); err != nil {
		return store.Job{}, err
	}
	return job, nil
}

// Stream serves the job's event history and live updates over SSE. A
// connection without Last-Event-ID starts from the beginning of the retained
// stream so late viewers see the full log.
func (s *Service) Stream(w http.ResponseWriter, r *http.Request, id string) error {
	if _, err := s.store.JobByID(r.Context(), id); err != nil {
		return err
	}
	if r.Header.Get(httpx.HeaderLastEventId) == "" {
		r.Header.Set(httpx.HeaderLastEventId, "0")
	}

	stream, err := s.broadcaster.WithReplay(w, r, s.replayer(id), s.topic(id))
	if err != nil {
		return err
	}
	defer func() {
		s.broadcaster.Unregister(context.Background(), stream)
		_ = stream.Close()
	}()

	<-r.Context().Done()
	return nil
}

// Close stops workers, closes SSE connections, and releases Redis. The Redis
// client is owned by the service.
func (s *Service) Close() error {
	s.cancel()
	s.wg.Wait()
	broadcastErr := s.broadcaster.Close()
	clientErr := s.client.Close()
	return errors.Join(broadcastErr, clientErr)
}

func (s *Service) run(job store.Job, failAt int) {
	defer s.wg.Done()

	started := time.Now().UTC()
	job.Status = store.StatusRunning
	job.StartedAt = &started
	s.save(&job)
	s.emitStatus(job)

	for step := 1; step <= job.Steps; step++ {
		if !s.wait(job.ID, 0) {
			status, message := s.stopStatus()
			s.finish(&job, status, message)
			return
		}

		job.CurrentStep = step
		s.save(&job)
		s.emitLog(job.ID, step, "info", fmt.Sprintf(
			"step %d/%d: %s", step, job.Steps, stageName(step),
		))

		if failAt > 0 && step == failAt {
			s.emitLog(job.ID, step, "error", fmt.Sprintf("simulated failure at step %d", step))
			s.finish(&job, store.StatusFailed, fmt.Sprintf("simulated failure at step %d", step))
			return
		}

		if !s.wait(job.ID, s.cfg.StepDelay) {
			status, message := s.stopStatus()
			s.finish(&job, status, message)
			return
		}
	}

	s.finish(&job, store.StatusSucceeded, "")
}

// wait sleeps for d while polling for cancellation. A zero duration performs a
// single cancellation check. It returns false when the job should stop.
func (s *Service) wait(jobID string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	reported := false
	for {
		if s.ctx.Err() != nil {
			return false
		}
		cancelled, err := s.store.CancelRequested(s.ctx, jobID)
		if err != nil {
			if !reported {
				s.report(err)
				reported = true
			}
		} else if cancelled {
			return false
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return true
		}
		if remaining > 200*time.Millisecond {
			remaining = 200 * time.Millisecond
		}
		timer := time.NewTimer(remaining)
		select {
		case <-s.ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

// stopStatus distinguishes a cancel request from service shutdown.
func (s *Service) stopStatus() (store.Status, string) {
	if s.ctx.Err() != nil {
		return store.StatusFailed, "worker stopped"
	}
	return store.StatusCancelled, "cancelled"
}

func (s *Service) finish(job *store.Job, status store.Status, message string) {
	job.Status = status
	job.Error = message
	finished := time.Now().UTC()
	job.FinishedAt = &finished

	// The final write must complete even during shutdown, so it does not use
	// the canceled service context.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.store.SaveJob(ctx, *job); err != nil {
		s.report(err)
	}
	if err := s.store.ClearCancel(ctx, job.ID); err != nil {
		s.report(err)
	}
	s.emitStatus(*job)
}

func (s *Service) save(job *store.Job) {
	if err := s.store.SaveJob(s.ctx, *job); err != nil {
		s.report(err)
	}
}

func (s *Service) emitStatus(job store.Job) {
	s.emit(job.ID, "status", statusEvent{
		Status: job.Status,
		Step:   job.CurrentStep,
		Error:  job.Error,
		At:     time.Now().UTC(),
	})
}

func (s *Service) emitLog(jobID string, step int, level, message string) {
	s.emit(jobID, "log", logEvent{
		Message: message,
		Level:   level,
		Step:    step,
		At:      time.Now().UTC(),
	})
}

func (s *Service) emit(jobID, name string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		s.report(fmt.Errorf("marshal event: %w", err))
		return
	}

	event := s.replayer(jobID).Store(zsse.Event{Name: name, Data: data})
	if s.ctx.Err() != nil {
		return
	}
	s.broadcaster.BroadcastTo(s.ctx, s.topic(jobID), event)
}

func (s *Service) replayer(jobID string) *redissse.Replayer {
	return redissse.NewReplayer(s.client, redissse.ReplayerConfig{
		StreamKey: s.cfg.StreamKey,
		Topic:     s.topic(jobID),
		MaxLen:    s.cfg.StreamMaxLen,
		OnError:   s.report,
	})
}

func (s *Service) topic(jobID string) string {
	return "job:" + jobID
}

func (s *Service) report(err error) {
	if err == nil {
		return
	}
	if s.cfg.OnError != nil {
		s.cfg.OnError(err)
		return
	}
	log.Printf("jobs: %v", err)
}

type statusEvent struct {
	Status store.Status `json:"status"`
	Step   int          `json:"step,omitempty"`
	Error  string       `json:"error,omitempty"`
	At     time.Time    `json:"at"`
}

type logEvent struct {
	Message string    `json:"message"`
	Level   string    `json:"level"`
	Step    int       `json:"step,omitempty"`
	At      time.Time `json:"at"`
}

var stages = []string{
	"prepare workspace",
	"resolve dependencies",
	"compile",
	"run tests",
	"package artifact",
	"publish",
}

func stageName(step int) string {
	return stages[(step-1)%len(stages)]
}
