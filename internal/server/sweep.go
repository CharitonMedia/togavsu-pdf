package server

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// The retention sweep: working copies unused for work_retention_hours are removed with
// their folders, and so are abandoned uploads, finished jobs' records and anything left
// in tmp/ or jobs/ that no running job owns. Nothing in the work folder is a firm record.

func (s *Server) sweeper() {
	defer s.wg.Done()
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			if err := s.Sweep(context.Background()); err != nil {
				s.logf("pdf: retention sweep: %v", err)
			}
		}
	}
}

// Sweep removes everything older than the retention setting, measured from last use.
func (s *Server) Sweep(ctx context.Context) error {
	done, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer done()
	// The firm's retention, or no sweep: the shipped default could be shorter than the
	// firm's and remove documents the firm keeps.
	st, err := s.readSettings(ctx)
	if err != nil {
		return fmt.Errorf("retention sweep skipped, settings unread: %w", err)
	}
	hours := s.intSetting(st, "work_retention_hours")
	cutoff := s.now().Add(-time.Duration(hours) * hour)
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id FROM workspace_documents WHERE last_used_at < $1`, cutoff)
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
	if err := closeRows(rows); err != nil {
		return err
	}
	if s.docsExpiring != nil {
		s.docsExpiring(ids)
	}
	for _, id := range ids {
		// A waiting or running job still reads it.
		if s.docHeld(id) {
			continue
		}
		if err := s.removeExpiredDoc(ctx, id, cutoff); err != nil {
			return err
		}
	}
	rows, err = s.c.DB.QueryContext(ctx, `SELECT id FROM uploads WHERE updated_at < $1`, cutoff)
	if err != nil {
		return err
	}
	var uploads []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		uploads = append(uploads, id)
	}
	if err := closeRows(rows); err != nil {
		return err
	}
	if s.uploadsExpiring != nil {
		s.uploadsExpiring(uploads)
	}
	for _, id := range uploads {
		if err := s.removeExpiredUpload(ctx, id, cutoff); err != nil {
			return err
		}
	}
	if _, err := s.c.DB.ExecContext(ctx, `DELETE FROM jobs WHERE finished_at IS NOT NULL AND finished_at < $1`, cutoff); err != nil {
		return err
	}
	s.jobs.forget(cutoff)
	// Strays: document folders with no record, job folders no live job owns, and tmp/
	// files older than the cutoff.
	if err := s.sweepOrphanDocs(ctx); err != nil {
		return err
	}
	if entries, err := os.ReadDir(filepath.Join(s.c.WorkRoot, jobsDir)); err == nil {
		for _, e := range entries {
			if !s.jobLive(e.Name()) {
				_ = os.RemoveAll(filepath.Join(s.c.WorkRoot, jobsDir, e.Name()))
			}
		}
	}
	live := map[string]bool{}
	rows, err = s.c.DB.QueryContext(ctx, `SELECT id FROM uploads`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		live[id+".part"] = true
	}
	if err := closeRows(rows); err != nil {
		return err
	}
	if entries, err := os.ReadDir(filepath.Join(s.c.WorkRoot, tmpDir)); err == nil {
		for _, e := range entries {
			info, err := e.Info()
			if err != nil || live[e.Name()] || info.ModTime().After(cutoff) {
				continue
			}
			_ = os.RemoveAll(filepath.Join(s.c.WorkRoot, tmpDir, e.Name()))
		}
	}
	return nil
}

// sweepOrphanDocs removes document folders that have no record. It holds docMu, so no
// document is between making its folder and inserting its row while it looks: a folder
// with no record then is one nothing will record.
func (s *Server) sweepOrphanDocs(ctx context.Context) error {
	s.docMu.Lock()
	defer s.docMu.Unlock()
	known := map[string]bool{}
	rows, err := s.c.DB.QueryContext(ctx, `SELECT id FROM workspace_documents`)
	if err != nil {
		return err
	}
	if s.docsListed != nil {
		s.docsListed(rows)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		known[id] = true
	}
	// A list cut short (a lost connection, a cancelled sweep) is not every document:
	// deleting by it would take live documents' folders.
	if err := closeRows(rows); err != nil {
		return err
	}
	if entries, err := os.ReadDir(filepath.Join(s.c.WorkRoot, docsDir)); err == nil {
		for _, e := range entries {
			if !known[e.Name()] {
				_ = os.RemoveAll(filepath.Join(s.c.WorkRoot, docsDir, e.Name()))
			}
		}
	}
	return nil
}

// jobLive reports whether a job this process holds is waiting or running.
func (s *Server) jobLive(id string) bool {
	s.jobs.mu.Lock()
	j := s.jobs.byID[id]
	s.jobs.mu.Unlock()
	if j == nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.status == jobQueued || j.status == jobRunning
}

// closeRows closes rows and returns the error that ended their iteration, if any.
func closeRows(rows *sql.Rows) error {
	err := rows.Err()
	if cerr := rows.Close(); err == nil {
		err = cerr
	}
	return err
}

// removeExpiredUpload removes an upload the sweep chose, under the upload's own lock,
// and only if it still hasn't been used since the cutoff: a chunk that was being
// written when it was chosen holds the lock and records itself first.
func (s *Server) removeExpiredUpload(ctx context.Context, id string, cutoff time.Time) error {
	defer s.lockUpload(id)()
	res, err := s.c.DB.ExecContext(ctx, `DELETE FROM uploads WHERE id = $1 AND updated_at < $2`, id, cutoff)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n > zero64 {
		_ = os.Remove(s.partPath(id))
	}
	return nil
}
