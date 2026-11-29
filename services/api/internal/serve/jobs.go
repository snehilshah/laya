package serve

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Progress is the per-tick payload emitted by download runners.
type Progress struct {
	Bytes   int64   `json:"bytes"`
	Total   int64   `json:"total"`
	Percent float64 `json:"percent"` // 0..1; -1 if Total unknown
	Stage   string  `json:"stage"`   // metadata|download|encode|tag|done
	Note    string  `json:"note,omitempty"`
}

// JobSnapshot is the publicly visible job state. Mirrors the in-memory
// Job struct but is safe to JSON-encode under a read lock.
type JobSnapshot struct {
	ID          string    `json:"id"`
	Service     string    `json:"service"`
	Status      string    `json:"status"` // queued|running|done|error|canceled
	Progress    Progress  `json:"progress"`
	Title       string    `json:"title,omitempty"`
	Artist      string    `json:"artist,omitempty"`
	Album       string    `json:"album,omitempty"`
	Filename    string    `json:"filename,omitempty"`
	URL         string    `json:"url,omitempty"`
	Format      string    `json:"format,omitempty"`
	Error       *ErrBody  `json:"error,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at,omitempty"`
}

type Job struct {
	id       string
	service  string
	mu       sync.RWMutex
	snap     JobSnapshot
	subs     map[chan JobSnapshot]struct{}
	done     chan struct{}
	cancel   context.CancelFunc
	tmpDir   string
	filePath string
}

func (j *Job) Snapshot() JobSnapshot {
	j.mu.RLock()
	defer j.mu.RUnlock()
	s := j.snap
	return s
}

// Update mutates the snapshot under lock and broadcasts.
func (j *Job) Update(fn func(s *JobSnapshot)) {
	j.mu.Lock()
	fn(&j.snap)
	cp := j.snap
	subs := make([]chan JobSnapshot, 0, len(j.subs))
	for c := range j.subs {
		subs = append(subs, c)
	}
	j.mu.Unlock()
	for _, c := range subs {
		select {
		case c <- cp:
		default:
		}
	}
}

func (j *Job) ReportProgress(p Progress) {
	j.Update(func(s *JobSnapshot) { s.Progress = p })
}

func (j *Job) subscribe() chan JobSnapshot {
	ch := make(chan JobSnapshot, 8)
	j.mu.Lock()
	j.subs[ch] = struct{}{}
	cur := j.snap
	j.mu.Unlock()
	// Prime with current state so late subscribers get the latest.
	select {
	case ch <- cur:
	default:
	}
	return ch
}

func (j *Job) unsubscribe(ch chan JobSnapshot) {
	j.mu.Lock()
	delete(j.subs, ch)
	j.mu.Unlock()
	close(ch)
}

type JobStore struct {
	mu   sync.Mutex
	jobs map[string]*Job
	// slots gates concurrent downloads — buffered channel acts as a
	// counting semaphore. New() inserts into slots before running
	// the runner; the slot is released when the runner returns.
	slots chan struct{}
}

// DefaultConcurrency is the per-service parallel download cap. The
// limit exists primarily to avoid hammering Spotify's token refresh
// path and Deezer's media service from many sessions at once.
const DefaultConcurrency = 2

func NewJobStore() *JobStore {
	return NewJobStoreN(DefaultConcurrency)
}

func NewJobStoreN(concurrency int) *JobStore {
	if concurrency < 1 {
		concurrency = 1
	}
	s := &JobStore{
		jobs:  map[string]*Job{},
		slots: make(chan struct{}, concurrency),
	}
	go s.gcLoop()
	return s
}

// New creates and registers a job with the given service tag.
// runFn runs in a goroutine; it should populate metadata on the job
// and produce the output file at job.FilePath().
func (s *JobStore) New(parentCtx context.Context, service, url, format string,
	runFn func(ctx context.Context, j *Job) error) (*Job, error) {

	id := newJobID()
	tmpDir, err := os.MkdirTemp("", service+"-job-*")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	_ = parentCtx // we intentionally detach: the HTTP request that created
	//              the job returns immediately; cancel only via DELETE.

	j := &Job{
		id:      id,
		service: service,
		subs:    map[chan JobSnapshot]struct{}{},
		done:    make(chan struct{}),
		cancel:  cancel,
		tmpDir:  tmpDir,
		snap: JobSnapshot{
			ID:        id,
			Service:   service,
			Status:    "queued",
			URL:       url,
			Format:    format,
			StartedAt: time.Now().UTC(),
			Progress:  Progress{Percent: -1, Stage: "queued"},
		},
	}
	s.mu.Lock()
	s.jobs[id] = j
	s.mu.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				j.Update(func(snap *JobSnapshot) {
					snap.Status = "error"
					snap.Error = &ErrBody{Code: "panic", Message: fmt.Sprintf("%v", r)}
					snap.CompletedAt = time.Now().UTC()
				})
			}
			close(j.done)
		}()
		// Block until a concurrency slot is free. The job stays in the
		// "queued" status during this wait so the UI can show it as
		// pending. If the job is canceled before a slot frees up,
		// abort without consuming a slot.
		select {
		case s.slots <- struct{}{}:
		case <-ctx.Done():
			j.Update(func(snap *JobSnapshot) {
				snap.Status = "canceled"
				snap.Error = &ErrBody{Code: "canceled", Message: "job canceled while queued"}
				snap.CompletedAt = time.Now().UTC()
			})
			return
		}
		defer func() { <-s.slots }()

		// Re-check cancel between slot acquisition and runFn so we
		// don't start work the user already gave up on.
		if ctx.Err() != nil {
			j.Update(func(snap *JobSnapshot) {
				snap.Status = "canceled"
				snap.Error = &ErrBody{Code: "canceled", Message: ctx.Err().Error()}
				snap.CompletedAt = time.Now().UTC()
			})
			return
		}

		j.Update(func(s *JobSnapshot) {
			s.Status = "running"
			s.Progress.Stage = "metadata"
		})
		err := runFn(ctx, j)
		if err != nil {
			status := "error"
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				status = "canceled"
			}
			j.Update(func(s *JobSnapshot) {
				s.Status = status
				s.Error = errBodyFor(err)
				s.CompletedAt = time.Now().UTC()
			})
			return
		}
		j.Update(func(s *JobSnapshot) {
			s.Status = "done"
			s.Progress = Progress{Percent: 1, Bytes: s.Progress.Total, Total: s.Progress.Total, Stage: "done"}
			s.CompletedAt = time.Now().UTC()
		})
	}()
	return j, nil
}

func (s *JobStore) Get(id string) *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobs[id]
}

// Cancel signals the job to stop. The job runner moves it to the
// "canceled" state on its own; the entry stays in the store so the
// UI can render the final state. Call Delete to drop it.
func (s *JobStore) Cancel(id string) bool {
	s.mu.Lock()
	j := s.jobs[id]
	s.mu.Unlock()
	if j == nil {
		return false
	}
	j.cancel()
	return true
}

// Delete cancels (if running) and removes the job + its tmp dir.
// Returns true if the job existed.
func (s *JobStore) Delete(id string) bool {
	s.mu.Lock()
	j := s.jobs[id]
	delete(s.jobs, id)
	s.mu.Unlock()
	if j == nil {
		return false
	}
	j.cancel()
	go func() {
		// Wait for the runner to finish (so we don't yank tmpDir out
		// from under it), then clean up. Don't block the HTTP request.
		<-j.done
		_ = os.RemoveAll(j.tmpDir)
	}()
	return true
}

// gcLoop reaps jobs older than 30 minutes (done or errored) to keep
// the tmp dir from growing forever. Running jobs are left alone.
func (s *JobStore) gcLoop() {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for range t.C {
		cutoff := time.Now().Add(-30 * time.Minute)
		s.mu.Lock()
		for id, j := range s.jobs {
			sn := j.Snapshot()
			if (sn.Status == "done" || sn.Status == "error") && !sn.CompletedAt.IsZero() && sn.CompletedAt.Before(cutoff) {
				delete(s.jobs, id)
				go func(j *Job) { _ = os.RemoveAll(j.tmpDir) }(j)
			}
		}
		s.mu.Unlock()
	}
}

// ---- handlers ----

// Register wires the job endpoints under both the legacy /api/jobs/*
// path and the service-namespaced /api/{service}/jobs/* path. The
// namespaced form is required so the Vite dev proxy can route by
// service prefix to the correct backend.
func (s *JobStore) Register(mux *http.ServeMux, service string) {
	mux.HandleFunc("/api/jobs/", s.dispatch)
	mux.HandleFunc("/api/"+service+"/jobs/", s.dispatch)
}

func (s *JobStore) dispatch(w http.ResponseWriter, r *http.Request) {
	// Routes (either prefix works):
	//   GET    /api/jobs/{id}              | /api/{svc}/jobs/{id}
	//   GET    /api/jobs/{id}/events       | /api/{svc}/jobs/{id}/events
	//   GET    /api/jobs/{id}/file         | /api/{svc}/jobs/{id}/file
	//   DELETE /api/jobs/{id}              | /api/{svc}/jobs/{id}
	p := r.URL.Path
	// Strip whichever prefix matched.
	if i := strings.Index(p, "/jobs/"); i >= 0 {
		p = p[i+len("/jobs/"):]
	}
	parts := strings.SplitN(p, "/", 2)
	id := parts[0]
	j := s.Get(id)
	if j == nil {
		WriteErr(w, http.StatusNotFound, "no_such_job", "job not found")
		return
	}
	tail := ""
	if len(parts) > 1 {
		tail = parts[1]
	}
	switch {
	case r.Method == http.MethodDelete && tail == "":
		// DELETE = cancel + drop after the runner exits. Returns the
		// current snapshot so the UI doesn't have to race the SSE.
		s.Cancel(id)
		// Defer hard removal until the runner observes the cancel
		// (avoids tmpDir being yanked mid-encode).
		go func(j *Job) {
			<-j.done
			s.mu.Lock()
			delete(s.jobs, j.id)
			s.mu.Unlock()
			_ = os.RemoveAll(j.tmpDir)
		}(j)
		WriteJSON(w, 200, j.Snapshot())
	case r.Method == http.MethodGet && tail == "":
		WriteJSON(w, 200, j.Snapshot())
	case r.Method == http.MethodGet && tail == "events":
		j.serveSSE(w, r)
	case r.Method == http.MethodGet && tail == "file":
		j.serveFile(w)
	default:
		WriteErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "unsupported method/path")
	}
}

func (j *Job) serveSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteErr(w, http.StatusInternalServerError, "no_flusher", "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	sub := j.subscribe()
	defer j.unsubscribe(sub)

	send := func(snap JobSnapshot) bool {
		b, _ := json.Marshal(snap)
		if _, err := fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	// Keep-alive ticker every 15s so proxies don't drop the conn.
	ka := time.NewTicker(15 * time.Second)
	defer ka.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-j.done:
			// Drain any final updates the runner may have produced
			// between status->done and close(done).
			select {
			case snap := <-sub:
				_ = send(snap)
			default:
				_ = send(j.Snapshot())
			}
			return
		case snap, ok := <-sub:
			if !ok {
				return
			}
			if !send(snap) {
				return
			}
		case <-ka.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (j *Job) serveFile(w http.ResponseWriter) {
	sn := j.Snapshot()
	if sn.Status != "done" {
		WriteErrDetail(w, http.StatusConflict, "not_ready",
			"job not finished (status: "+sn.Status+")", "")
		return
	}
	if j.filePath == "" {
		WriteErr(w, http.StatusInternalServerError, "no_file", "job completed without output file")
		return
	}
	streamFile(w, j.filePath)
}

// FilePath / SetFilePath let runners report where the output lives.
func (j *Job) SetFilePath(p string) {
	j.mu.Lock()
	j.filePath = p
	j.snap.Filename = filepath.Base(p)
	j.mu.Unlock()
}

func (j *Job) TmpDir() string { return j.tmpDir }

func newJobID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func errBodyFor(err error) *ErrBody {
	if err == nil {
		return nil
	}
	if he, ok := err.(httpErr); ok {
		return &ErrBody{Code: he.tag, Message: he.msg}
	}
	return &ErrBody{Code: "error", Message: err.Error()}
}
