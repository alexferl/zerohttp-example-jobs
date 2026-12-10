package jobs

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type streamRecorder struct {
	mu     sync.Mutex
	header http.Header
	body   bytes.Buffer
}

func newStreamRecorder() *streamRecorder {
	return &streamRecorder{header: make(http.Header)}
}

func (r *streamRecorder) Header() http.Header { return r.header }

func (r *streamRecorder) WriteHeader(int) {}

func (r *streamRecorder) Flush() {}

func (r *streamRecorder) SetWriteDeadline(time.Time) error { return nil }

func (r *streamRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.Write(p)
}

func (r *streamRecorder) BodyString() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.String()
}

func TestStreamReplaysJobHistory(t *testing.T) {
	svc := newTestService(t, 5*time.Millisecond)
	job, err := svc.Create(context.Background(), "stream", 2, 0)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	waitForStatus(t, svc, job.ID, "succeeded")

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/jobs/"+job.ID+"/events", nil)
	rec := newStreamRecorder()
	done := make(chan error, 1)
	go func() { done <- svc.Stream(rec, req, job.ID) }()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(rec.BodyString(), `"status":"succeeded"`) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	body := rec.BodyString()
	if !strings.Contains(body, `"message":"step 1/2: prepare workspace"`) ||
		!strings.Contains(body, `"message":"step 2/2: resolve dependencies"`) ||
		!strings.Contains(body, `"status":"succeeded"`) {
		t.Fatalf("stream body missing replayed events:\n%s", body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q", ct)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stream did not return after the request context was canceled")
	}
}

func TestStreamResumesAfterLastEventID(t *testing.T) {
	svc := newTestService(t, 5*time.Millisecond)
	job, err := svc.Create(context.Background(), "resume", 3, 0)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	waitForStatus(t, svc, job.ID, "succeeded")

	// Collect the history and pick the ID of the second log event.
	first := streamUntil(t, svc, job.ID, "")
	lines := strings.Split(first, "\n")
	var afterID string
	for i, line := range lines {
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, "step 1/3") {
			for j := i - 1; j >= 0; j-- {
				if strings.HasPrefix(lines[j], "id: ") {
					afterID = strings.TrimPrefix(lines[j], "id: ")
					break
				}
			}
		}
	}
	if afterID == "" {
		t.Fatalf("did not find an event ID in:\n%s", first)
	}

	resumed := streamUntil(t, svc, job.ID, afterID)
	if strings.Contains(resumed, "step 1/3") {
		t.Fatalf("resumed stream replayed an event at or before Last-Event-ID:\n%s", resumed)
	}
	if !strings.Contains(resumed, "step 2/3") || !strings.Contains(resumed, `"status":"succeeded"`) {
		t.Fatalf("resumed stream is missing later events:\n%s", resumed)
	}
}

// streamUntil opens an SSE stream, waits for the terminal status, and returns
// the received body.
func streamUntil(t *testing.T, svc *Service, jobID, lastEventID string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/events", nil)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	rec := newStreamRecorder()
	done := make(chan error, 1)
	go func() { done <- svc.Stream(rec, req, jobID) }()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(rec.BodyString(), `"status":"succeeded"`) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stream did not return after the request context was canceled")
	}
	return rec.BodyString()
}
