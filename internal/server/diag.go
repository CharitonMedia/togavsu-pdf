package server

import (
	"context"
	"io/fs"
	"net/http"
	"path/filepath"
	"sync"
	"time"
)

// diagRing keeps the most recent diagnostic events the app recorded, already scrubbed by
// RaioPDF's diagnostics_scrub_text policy in raio-serverd. Nothing is written to disk.
type diagRing struct {
	mu     sync.Mutex
	events []diagEvent
}

type diagEvent struct {
	At   string `json:"at"`
	Text string `json:"text"`
}

func newDiagRing() *diagRing { return &diagRing{} }

func (d *diagRing) add(at time.Time, text string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, diagEvent{At: at.UTC().Format(time.RFC3339), Text: text})
	if len(d.events) > diagEvents {
		d.events = d.events[len(d.events)-diagEvents:]
	}
}

func (d *diagRing) list() []diagEvent {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]diagEvent{}, d.events...)
}

// diagnostics is what the admin diagnostics page shows: no document, path or name.
type diagnostics struct {
	Version   string            `json:"version"`
	Engine    map[string]any    `json:"engine"`
	Tools     map[string]string `json:"tools"`
	Jobs      map[string]int    `json:"jobs"`
	Documents int               `json:"documents"`
	WorkFiles int               `json:"work_files"`
	WorkBytes int64             `json:"work_bytes"`
	Events    []diagEvent       `json:"events"`
}

func (s *Server) diagnosticsFor(ctx context.Context) (diagnostics, error) {
	d := diagnostics{Version: versionString(), Engine: map[string]any{"answering": false, "running": false}, Tools: map[string]string{},
		Jobs: map[string]int{}, Events: s.diag.list()}
	if h, err := s.c.Serverd.Health(ctx); err == nil {
		d.Engine = map[string]any{"answering": h.OK, "running": h.Engine.Running}
		if h.Tools != nil {
			d.Tools = h.Tools
		}
	}
	rows, err := s.c.DB.QueryContext(ctx, `SELECT status, count(*) FROM jobs GROUP BY status`)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			rows.Close()
			return d, err
		}
		d.Jobs[st] = n
	}
	rows.Close()
	if err := s.c.DB.QueryRowContext(ctx, `SELECT count(*) FROM workspace_documents`).Scan(&d.Documents); err != nil {
		return d, err
	}
	_ = filepath.WalkDir(s.c.WorkRoot, func(_ string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return nil
		}
		if info, err := e.Info(); err == nil {
			d.WorkFiles++
			d.WorkBytes += info.Size()
		}
		return nil
	})
	return d, nil
}

func (s *Server) getDiagnostics(w http.ResponseWriter, r *http.Request, v viewer) {
	d, err := s.diagnosticsFor(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}
