package api

import (
	"context"
	"errors"
	"net/http"

	zh "github.com/alexferl/zerohttp"
	"github.com/alexferl/zerohttp/openapi"

	"github.com/alexferl/zerohttp-example-jobs/internal/jobs"
	"github.com/alexferl/zerohttp-example-jobs/internal/store"
)

// Jobs is the job service the handlers depend on. It is an interface so tests
// can use a fake without Redis.
type Jobs interface {
	Ping(ctx context.Context) error
	Create(ctx context.Context, name string, steps, failAt int) (store.Job, error)
	Get(ctx context.Context, id string) (store.Job, error)
	List(ctx context.Context, limit int) ([]store.Job, error)
	Cancel(ctx context.Context, id string) (store.Job, error)
	Stream(w http.ResponseWriter, r *http.Request, id string) error
}

// Handler serves the job endpoints.
type Handler struct {
	Jobs Jobs
}

// List returns jobs.
func (h *Handler) List(w http.ResponseWriter, r *http.Request, req *ListJobsRequest) (*JobListResponse, error) {
	limit := 0
	if req.Limit != nil {
		limit = *req.Limit
	}

	records, err := h.Jobs.List(r.Context(), limit)
	if err != nil {
		return nil, err
	}

	out := make([]Job, len(records))
	for i, record := range records {
		out[i] = toJob(record)
	}
	return &JobListResponse{Jobs: out}, nil
}

// Create starts a job.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request, req *CreateJobRequest) (*DataResponse[Job], error) {
	steps := 5
	if req.Steps != nil {
		steps = *req.Steps
	}
	failAt := 0
	if req.FailAt != nil {
		failAt = *req.FailAt
	}
	if failAt > steps {
		return nil, zh.NewProblemDetail(http.StatusBadRequest, "failAt cannot be greater than steps.")
	}

	record, err := h.Jobs.Create(r.Context(), req.Name, steps, failAt)
	if err != nil {
		return nil, err
	}
	return &DataResponse[Job]{Data: toJob(record)}, nil
}

// Get returns a single job.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request, req *JobPathRequest) (*DataResponse[Job], error) {
	record, err := h.Jobs.Get(r.Context(), req.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, jobNotFound()
		}
		return nil, err
	}
	return &DataResponse[Job]{Data: toJob(record)}, nil
}

// Cancel requests cancellation of a running job.
func (h *Handler) Cancel(w http.ResponseWriter, r *http.Request, req *JobPathRequest) (*DataResponse[Job], error) {
	record, err := h.Jobs.Cancel(r.Context(), req.ID)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil, jobNotFound()
		case errors.Is(err, jobs.ErrFinished):
			return nil, zh.NewProblemDetail(http.StatusConflict, "Job already finished.")
		default:
			return nil, err
		}
	}
	return &DataResponse[Job]{Data: toJob(record)}, nil
}

// Stream forwards the SSE request to the job service.
func (h *Handler) Stream(w http.ResponseWriter, r *http.Request) error {
	if err := h.Jobs.Stream(w, r, zh.Param(r, "id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return jobNotFound()
		}
		return err
	}
	return nil
}

// RegisterRoutes registers the JSON endpoints.
func (h *Handler) RegisterRoutes(api zh.Router) {
	api.GET("/api/jobs", openapi.Handler[ListJobsRequest, JobListResponse](
		openapi.Endpoint{
			OperationID: "listJobs",
			Summary:     "List jobs",
			Tags:        []string{"jobs"},
		},
		h.List,
	))

	api.POST("/api/jobs", openapi.Handler[CreateJobRequest, DataResponse[Job]](
		openapi.Endpoint{
			OperationID: "createJob",
			Summary:     "Start a simulated pipeline job",
			Tags:        []string{"jobs"},
			Status:      http.StatusCreated,
		},
		h.Create,
	))

	api.GET("/api/jobs/{id}", openapi.Handler[JobPathRequest, DataResponse[Job]](
		openapi.Endpoint{
			OperationID: "getJob",
			Summary:     "Get a job",
			Tags:        []string{"jobs"},
		},
		h.Get,
	))

	api.POST("/api/jobs/{id}/cancel", openapi.Handler[JobPathRequest, DataResponse[Job]](
		openapi.Endpoint{
			OperationID: "cancelJob",
			Summary:     "Cancel a job",
			Tags:        []string{"jobs"},
			Status:      http.StatusAccepted,
		},
		h.Cancel,
	))
}

// RegisterStreamRoute registers the SSE endpoint outside the OpenAPI document.
func (h *Handler) RegisterStreamRoute(api zh.Router) {
	api.GET("/api/jobs/{id}/events", zh.HandlerFunc(h.Stream))
}

func toJob(j store.Job) Job {
	return Job{
		ID:          j.ID,
		Name:        j.Name,
		Status:      string(j.Status),
		Steps:       j.Steps,
		CurrentStep: j.CurrentStep,
		Error:       j.Error,
		CreatedAt:   j.CreatedAt,
		StartedAt:   j.StartedAt,
		FinishedAt:  j.FinishedAt,
	}
}

func jobNotFound() error {
	return zh.NewProblemDetail(http.StatusNotFound, "Job not found.")
}
