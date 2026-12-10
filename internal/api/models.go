// Package api contains the HTTP handlers and server wiring for the jobs
// example.
package api

import "time"

// Job is the public representation of a pipeline job.
type Job struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	Steps       int        `json:"steps"`
	CurrentStep int        `json:"currentStep"`
	Error       string     `json:"error,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	StartedAt   *time.Time `json:"startedAt,omitempty"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
}

// CreateJobRequest is the body of POST /api/jobs.
type CreateJobRequest struct {
	Name   string `json:"name" validate:"required,min=1,max=80"`
	Steps  *int   `json:"steps" validate:"omitempty,min=1,max=20"`
	FailAt *int   `json:"failAt" validate:"omitempty,min=1,max=20"`
}

// JobPathRequest is the request for routes addressing a single job.
type JobPathRequest struct {
	ID string `path:"id" validate:"required"`
}

// ListJobsRequest is the query for GET /api/jobs.
type ListJobsRequest struct {
	Limit *int `query:"limit" validate:"min=1,max=100"`
}

// JobListResponse is the body of GET /api/jobs.
type JobListResponse struct {
	Jobs []Job `json:"jobs"`
}

// DataResponse is a generic JSON envelope for simple payloads.
type DataResponse[T any] struct {
	Data T `json:"data"`
}
