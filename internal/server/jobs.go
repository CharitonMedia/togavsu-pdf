package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
)

// Jobs: every call that can take longer than a few seconds runs as a job, at most
// max_parallel_jobs at a time; the rest wait in order. Progress fans out to every
// reader of GET /jobs/{id}/events as NDJSON. A job's arguments live only in memory
// (a protect password travels in them) and its record keeps only status, the last
// progress, the result and the error.

// Job statuses.
const (
	jobQueued    = "queued"
	jobRunning   = "running"
	jobSucceeded = "succeeded"
	jobFailed    = "failed"
	jobCancelled = "cancelled"
)

// cancelledError is how a cancelled job ends (RaioPDF's PATH_OP_CANCELLED).
var cancelledError = &serverd.OpError{Code: "PATH_OP_CANCELLED", Message: "Operation cancelled. The document was left unchanged."}

// jobRun does a job's work. It reports progress through j.progress and returns the
// result the job answers with.
type jobRun func(ctx context.Context, j *job) (any, error)

type job struct {
	ID       string
	UserID   string
	MatterID string
	Kind     string
	Name     string
	// Event is the progress event name the app listens for (the Tauri event's name).
	Event string

	run    jobRun
	ctx    context.Context
	cancel context.CancelFunc

	mu              sync.Mutex
	status          string
	lines           [][]byte // NDJSON lines so far, the final one last
	lastProgress    json.RawMessage
	result          json.RawMessage
	errBody         *serverd.OpError
	cancelRequested bool
	// docs are the documents the job's arguments name, held from the retention sweep
	// until it ends.
	docs       []string
	changed    chan struct{} // closed and replaced on every new line
	finished   chan struct{}
	createdAt  time.Time
	finishedAt time.Time
}

func (j *job) snapshot() (status string, lines [][]byte, changed, finished chan struct{}) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.status, append([][]byte(nil), j.lines...), j.changed, j.finished
}

// progress records one progress payload and sends it to every reader.
func (j *job) progress(p json.RawMessage) {
	line, err := json.Marshal(map[string]any{"event": j.Event, "payload": p})
	if err != nil {
		return
	}
	j.mu.Lock()
	j.lastProgress = append(json.RawMessage(nil), p...)
	j.lines = append(j.lines, line)
	close(j.changed)
	j.changed = make(chan struct{})
	j.mu.Unlock()
}

// queue holds the jobs in memory: waiting in order, running, and finished ones until the
// retention sweep forgets them.
type queue struct {
	s       *Server
	mu      sync.Mutex
	pending []*job
	running int
	byID    map[string]*job
	wakeC   chan struct{}
}

func newQueue(s *Server) *queue {
	return &queue{s: s, byID: map[string]*job{}, wakeC: make(chan struct{}, one)}
}

func (q *queue) wake() {
	select {
	case q.wakeC <- struct{}{}:
	default:
	}
}

// dispatch starts waiting jobs while fewer than max_parallel_jobs run.
func (q *queue) dispatch() {
	defer q.s.wg.Done()
	for {
		select {
		case <-q.s.stop:
			return
		case <-q.wakeC:
		}
		max := one
		q.mu.Lock()
		waiting := len(q.pending)
		q.mu.Unlock()
		if waiting > zero {
			st := q.s.settings(context.Background())
			if n := q.s.intSetting(st, "max_parallel_jobs"); n > zero {
				max = n
			}
		}
		for {
			q.mu.Lock()
			if len(q.pending) == zero || q.running >= max {
				q.mu.Unlock()
				break
			}
			j := q.pending[zero]
			q.pending = q.pending[one:]
			q.running++
			q.mu.Unlock()
			go q.execute(j)
		}
	}
}

// execute runs one job inside a backup hold: a backup waits for running jobs to end, and
// no job starts while the module is quiet.
func (q *queue) execute(j *job) {
	s := q.s
	defer func() {
		q.mu.Lock()
		q.running--
		q.mu.Unlock()
		q.wake()
	}()
	done, err := s.begin(j.ctx)
	if err != nil {
		q.finish(j, nil, cancelledError)
		return
	}
	defer done()
	j.mu.Lock()
	if j.status != jobQueued {
		j.mu.Unlock()
		return
	}
	j.status = jobRunning
	j.mu.Unlock()
	if _, err := s.c.DB.ExecContext(context.Background(), `UPDATE jobs SET status = 'running', started_at = $2 WHERE id = $1`, j.ID, s.now()); err != nil {
		s.logf("pdf: job %s: %v", j.ID, err)
	}
	if err := os.MkdirAll(s.jobDir(j.ID), dirMode); err != nil {
		q.finish(j, nil, err)
		return
	}
	res, err := j.run(j.ctx, j)
	q.finish(j, res, err)
}

// finish records a job's end, sends the final line to its readers, and removes its job
// folder (outputs were already moved into documents or published). The folder goes
// before the readers are told, so a caller that has the result sees the work folder as
// the job leaves it.
func (q *queue) finish(j *job, res any, err error) {
	s := q.s
	status := jobSucceeded
	var final []byte
	var resRaw json.RawMessage
	var opErr *serverd.OpError
	j.mu.Lock()
	cancelled := j.cancelRequested
	j.mu.Unlock()
	if err != nil {
		var oe *serverd.OpError
		switch {
		case errors.As(err, &oe) && oe.Code == cancelledError.Code:
			status, opErr = jobCancelled, oe
		case cancelled:
			status, opErr = jobCancelled, cancelledError
		case errors.As(err, &oe):
			status, opErr = jobFailed, oe
		default:
			_, body := statusOf(err)
			status, opErr = jobFailed, &serverd.OpError{Code: body["code"], Message: body["message"]}
			s.logf("pdf: job %s (%s) failed: %v", j.ID, j.Name, err)
		}
		final, _ = json.Marshal(map[string]any{"error": opErr})
	} else {
		resRaw, _ = json.Marshal(res)
		final, _ = json.Marshal(map[string]any{"result": json.RawMessage(resRaw)})
	}
	_ = os.RemoveAll(s.jobDir(j.ID))
	now := s.now()
	j.mu.Lock()
	if j.status == jobSucceeded || j.status == jobFailed || j.status == jobCancelled {
		j.mu.Unlock()
		return
	}
	j.status, j.result, j.errBody, j.finishedAt = status, resRaw, opErr, now
	s.releaseDocs(j.docs)
	j.lines = append(j.lines, final)
	close(j.changed)
	j.changed = make(chan struct{})
	close(j.finished)
	progress := j.lastProgress
	j.mu.Unlock()
	var errRaw []byte
	if opErr != nil {
		errRaw, _ = json.Marshal(opErr)
	}
	if _, err := s.c.DB.ExecContext(context.Background(), `
UPDATE jobs SET status = $2, result = $3, error = $4, progress = $5, finished_at = $6 WHERE id = $1`,
		j.ID, status, nullJSON(resRaw), nullJSON(errRaw), nullJSON(progress), now); err != nil {
		s.logf("pdf: job %s: %v", j.ID, err)
	}
	j.cancel()
}

func nullJSON(b []byte) any {
	if len(b) == zero {
		return nil
	}
	return string(b)
}

func (s *Server) jobDir(id string) string { return filepath.Join(s.c.WorkRoot, jobsDir, id) }

// jobOut is the folder raio-serverd writes a job's outputs into.
func (s *Server) jobOut(id string) string { return filepath.Join(s.jobDir(id), "out") }

// enqueue records a job and puts it in line. id may be the app's own job token.
func (s *Server) enqueue(ctx context.Context, v viewer, id, kind, name, event, matterID string, docs []string, run jobRun) (*job, error) {
	if id == "" {
		id = s.newID()
	}
	jctx, cancel := context.WithCancel(context.Background())
	j := &job{ID: id, UserID: v.UserID, MatterID: matterID, Kind: kind, Name: name, Event: event, run: run, docs: docs,
		ctx: jctx, cancel: cancel, status: jobQueued, changed: make(chan struct{}), finished: make(chan struct{}), createdAt: s.now()}
	q := s.jobs
	q.mu.Lock()
	if _, taken := q.byID[id]; taken {
		q.mu.Unlock()
		cancel()
		return nil, conflict("INVALID_INPUT", "That job token is already in use.")
	}
	q.byID[id] = j
	q.mu.Unlock()
	s.holdDocs(docs)
	if _, err := s.c.DB.ExecContext(ctx, `
INSERT INTO jobs (id, user_id, matter_id, kind, name, status, created_at) VALUES ($1,$2,NULLIF($3,''),$4,$5,'queued',$6)`,
		id, v.UserID, matterID, kind, name, j.createdAt); err != nil {
		s.releaseDocs(docs)
		q.mu.Lock()
		delete(q.byID, id)
		q.mu.Unlock()
		cancel()
		return nil, err
	}
	q.mu.Lock()
	q.pending = append(q.pending, j)
	q.mu.Unlock()
	q.wake()
	return j, nil
}

// startJob enqueues a job inside a backup hold (the enqueue writes a row), then answers
// 202 with its id, or with ?wait=true waits for the end and answers the result.
func (s *Server) startJob(w http.ResponseWriter, r *http.Request, v viewer, id, kind, name, event, matterID string, docs []string, run jobRun) {
	if k, ok := r.Context().Value(jobKindKey{}).(string); ok && k != "" {
		kind = k // the agent API's op lane runs host commands as "op" jobs
	}
	done, err := s.begin(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	j, err := s.enqueue(r.Context(), v, id, kind, name, event, matterID, docs, run)
	done()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if wait, _ := strconv.ParseBool(r.URL.Query().Get("wait")); !wait {
		writeJSON(w, http.StatusAccepted, map[string]string{"job_id": j.ID})
		return
	}
	select {
	case <-j.finished:
	case <-r.Context().Done():
		return
	}
	j.mu.Lock()
	res, oe := j.result, j.errBody
	j.mu.Unlock()
	if oe != nil {
		s.fail(w, r, oe)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res)
}

// runJobCall runs a job's raio-serverd call. raio-serverd acknowledges a cancel for a
// call it isn't running without keeping it, so a cancel that came before the call
// started, or while it was starting, is honored here: a job cancelled before its call
// doesn't start it, and one cancelled during it ends cancelled (its outputs, in the job
// folder, go with it).
func (s *Server) runJobCall(ctx context.Context, j *job, path string, args map[string]any) (json.RawMessage, error) {
	cancelled := func() bool {
		j.mu.Lock()
		defer j.mu.Unlock()
		return j.cancelRequested
	}
	if cancelled() {
		return nil, cancelledError
	}
	res, err := s.c.Serverd.Run(ctx, path, j.ID, args, j.progress)
	if err == nil && cancelled() {
		return nil, cancelledError
	}
	return res, err
}

// cancelJob asks a job to stop. A waiting job ends at once; a running one is cancelled
// in raio-serverd (RaioPDF's cancel flags) and ends with PATH_OP_CANCELLED.
func (s *Server) cancelJobByID(ctx context.Context, v viewer, id string) error {
	q := s.jobs
	q.mu.Lock()
	j, ok := q.byID[id]
	if !ok || j.UserID != v.UserID {
		q.mu.Unlock()
		if !ok {
			// A finished job a previous process ran: nothing to stop, if it is the viewer's.
			var owner string
			err := s.c.DB.QueryRowContext(ctx, `SELECT user_id FROM jobs WHERE id = $1`, id).Scan(&owner)
			if err == nil && owner == v.UserID {
				return nil
			}
		}
		return notFound()
	}
	for i, p := range q.pending {
		if p == j {
			q.pending = append(q.pending[:i:i], q.pending[i+one:]...)
			break
		}
	}
	q.mu.Unlock()
	j.mu.Lock()
	status := j.status
	j.cancelRequested = true
	j.mu.Unlock()
	switch status {
	case jobQueued:
		q.finish(j, nil, cancelledError)
	case jobRunning:
		if err := s.c.Serverd.Cancel(ctx, j.ID); err != nil {
			j.cancel()
		}
	}
	return nil
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request, v viewer) {
	if err := s.cancelJobByID(r.Context(), v, r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// jobView is a job as the API answers it.
type jobView struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	Name       string          `json:"name"`
	Status     string          `json:"status"`
	MatterID   *string         `json:"matter_id"`
	CreatedAt  string          `json:"created_at"`
	FinishedAt *string         `json:"finished_at"`
	Progress   json.RawMessage `json:"progress,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      json.RawMessage `json:"error,omitempty"`
}

func (s *Server) loadJob(ctx context.Context, v viewer, id string) (jobView, error) {
	var jv jobView
	var matter sql.NullString
	var created time.Time
	var finished sql.NullTime
	var progress, result, errBody []byte
	err := s.c.DB.QueryRowContext(ctx, `
SELECT id, kind, name, status, matter_id, created_at, finished_at, progress, result, error FROM jobs WHERE id = $1 AND user_id = $2`, id, v.UserID).
		Scan(&jv.ID, &jv.Kind, &jv.Name, &jv.Status, &matter, &created, &finished, &progress, &result, &errBody)
	if errors.Is(err, sql.ErrNoRows) {
		return jobView{}, notFound()
	}
	if err != nil {
		return jobView{}, err
	}
	jv.MatterID = nullable(matter)
	jv.CreatedAt = created.UTC().Format(time.RFC3339)
	if finished.Valid {
		f := finished.Time.UTC().Format(time.RFC3339)
		jv.FinishedAt = &f
	}
	jv.Progress, jv.Result, jv.Error = progress, result, errBody
	// A job this process holds answers from memory. finish sets the terminal status in
	// memory before it writes the record, so a finished job's result, error and finish
	// time come from the same snapshot as its status, never from an older record.
	s.jobs.mu.Lock()
	j := s.jobs.byID[id]
	s.jobs.mu.Unlock()
	if j != nil {
		j.mu.Lock()
		jv.Status = j.status
		if len(j.lastProgress) > zero {
			jv.Progress = j.lastProgress
		}
		if j.status == jobSucceeded || j.status == jobFailed || j.status == jobCancelled {
			jv.Result, jv.Error = nil, nil
			if j.errBody != nil {
				jv.Error, _ = json.Marshal(j.errBody)
			} else {
				jv.Result = j.result
			}
			f := j.finishedAt.UTC().Format(time.RFC3339)
			jv.FinishedAt = &f
		}
		j.mu.Unlock()
	}
	return jv, nil
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request, v viewer) {
	jv, err := s.loadJob(r.Context(), v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, jv)
}

// listJobs lists the viewer's recent jobs, newest first, optionally on one matter.
func (s *Server) listJobs(w http.ResponseWriter, r *http.Request, v viewer) {
	out, err := s.recentJobList(r.Context(), v, r.URL.Query().Get("matter_id"), recentJobs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) recentJobList(ctx context.Context, v viewer, matterID string, limit int) ([]jobView, error) {
	rows, err := s.c.DB.QueryContext(ctx, `
SELECT id FROM jobs WHERE user_id = $1 AND ($2 = '' OR matter_id = $2) ORDER BY created_at DESC, id DESC LIMIT $3`, v.UserID, matterID, limit)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := []jobView{}
	for _, id := range ids {
		jv, err := s.loadJob(ctx, v, id)
		if err != nil {
			return nil, err
		}
		jv.Result, jv.Progress = nil, nil
		out = append(out, jv)
	}
	return out, nil
}

// streamJobEvents writes the job's progress lines as NDJSON as they come, then its final
// result or error line, and ends.
func (s *Server) streamJobEvents(w http.ResponseWriter, r *http.Request, v viewer) {
	id := r.PathValue("id")
	s.jobs.mu.Lock()
	j := s.jobs.byID[id]
	s.jobs.mu.Unlock()
	if j == nil || j.UserID != v.UserID {
		// Not in memory: the record's final line, if the job is the viewer's and ended.
		jv, err := s.loadJob(r.Context(), v, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-store")
		var line []byte
		switch {
		case len(jv.Error) > zero:
			line, _ = json.Marshal(map[string]any{"error": jv.Error})
		case len(jv.Result) > zero:
			line, _ = json.Marshal(map[string]any{"result": jv.Result})
		default:
			line, _ = json.Marshal(map[string]any{"error": &serverd.OpError{Code: "OP_FAILED", Message: "This job didn't finish."}})
		}
		_, _ = w.Write(append(line, '\n'))
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	sent := zero
	for {
		status, lines, changed, _ := j.snapshot()
		for ; sent < len(lines); sent++ {
			if _, err := w.Write(append(lines[sent], '\n')); err != nil {
				return
			}
		}
		if flusher != nil {
			flusher.Flush()
		}
		if status == jobSucceeded || status == jobFailed || status == jobCancelled {
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		}
	}
}

// recoverJobs marks jobs a previous process left waiting or running as failed and
// removes their job folders: their arguments died with that process.
func (s *Server) recoverJobs(ctx context.Context) error {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id FROM jobs WHERE status IN ('queued', 'running')`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	body, _ := json.Marshal(&serverd.OpError{Code: "OP_FAILED", Message: "The module restarted before this job finished. Run it again."})
	for _, id := range ids {
		if _, err := s.c.DB.ExecContext(ctx, `UPDATE jobs SET status = 'failed', error = $2, finished_at = $3 WHERE id = $1`, id, string(body), s.now()); err != nil {
			return err
		}
		_ = os.RemoveAll(s.jobDir(id))
	}
	return nil
}

// stopAll cancels every job this process holds (shutdown).
func (q *queue) stopAll() {
	q.mu.Lock()
	jobs := make([]*job, zero, len(q.byID))
	for _, j := range q.byID {
		jobs = append(jobs, j)
	}
	q.mu.Unlock()
	for _, j := range jobs {
		j.cancel()
	}
}

// forget drops finished jobs from memory that ended before cutoff.
func (q *queue) forget(cutoff time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for id, j := range q.byID {
		j.mu.Lock()
		old := !j.finishedAt.IsZero() && j.finishedAt.Before(cutoff)
		j.mu.Unlock()
		if old {
			delete(q.byID, id)
		}
	}
}
