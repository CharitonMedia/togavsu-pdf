package server

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Chunked uploads of a local PDF (drag and drop in the app): the chunks go to
// tmp/<upload id>.part, and finishing makes an unsaved document with no source file.

// uploadLock serializes the requests on one upload: a chunk's offset check, append and
// counter update, and finish and abort, so a retried chunk that overlaps the original
// can't append the same bytes twice.
type uploadLock struct {
	mu   sync.Mutex
	refs int
}

// lockUpload holds the upload's lock until the returned func is called.
func (s *Server) lockUpload(id string) func() {
	s.uploadsMu.Lock()
	if s.uploads == nil {
		s.uploads = map[string]*uploadLock{}
	}
	l := s.uploads[id]
	if l == nil {
		l = &uploadLock{}
		s.uploads[id] = l
	}
	l.refs++
	s.uploadsMu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		s.uploadsMu.Lock()
		l.refs--
		if l.refs == zero {
			delete(s.uploads, id)
		}
		s.uploadsMu.Unlock()
	}
}

func (s *Server) partPath(id string) string {
	return filepath.Join(s.c.WorkRoot, tmpDir, id+".part")
}

type uploadRow struct {
	ID       string
	UserID   string
	Name     string
	Size     int64
	Received int64
}

func (s *Server) uploadFor(r *http.Request, v viewer) (uploadRow, error) {
	var u uploadRow
	err := s.c.DB.QueryRowContext(r.Context(), `SELECT id, user_id, name, size_bytes, received_bytes FROM uploads WHERE id = $1 AND user_id = $2`,
		r.PathValue("upload_id"), v.UserID).Scan(&u.ID, &u.UserID, &u.Name, &u.Size, &u.Received)
	if errors.Is(err, sql.ErrNoRows) {
		return uploadRow{}, notFound()
	}
	return u, err
}

func uploadView(u uploadRow) map[string]any {
	return map[string]any{"upload_id": u.ID, "received": u.Received, "size": u.Size}
}

type startUploadInput struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func (s *Server) startUpload(w http.ResponseWriter, r *http.Request, v viewer) {
	var in startUploadInput
	if err := readJSON(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Size <= zero64 {
		s.fail(w, r, invalid("Give the file's size in bytes (size)."))
		return
	}
	if in.Size > s.maxInput(s.settings(r.Context())) {
		s.fail(w, r, errTooLarge)
		return
	}
	u := uploadRow{ID: s.newID(), UserID: v.UserID, Name: cleanName(in.Name, "upload.pdf"), Size: in.Size}
	f, err := os.OpenFile(s.partPath(u.ID), os.O_CREATE|os.O_EXCL|os.O_WRONLY, fileMode)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = f.Close()
	now := s.now()
	if _, err := s.c.DB.ExecContext(r.Context(), `INSERT INTO uploads (id, user_id, name, size_bytes, received_bytes, created_at, updated_at) VALUES ($1,$2,$3,$4,0,$5,$5)`,
		u.ID, u.UserID, u.Name, u.Size, now); err != nil {
		_ = os.Remove(s.partPath(u.ID))
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, uploadView(u))
}

// putUploadChunk appends one chunk. Its offset (X-Upload-Offset, or ?offset=) must be
// the bytes received so far, and the chunk may not run past the declared size.
func (s *Server) putUploadChunk(w http.ResponseWriter, r *http.Request, v viewer) {
	defer s.lockUpload(r.PathValue("upload_id"))()
	u, err := s.uploadFor(r, v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	raw := r.Header.Get("X-Upload-Offset")
	if raw == "" {
		raw = r.URL.Query().Get("offset")
	}
	off, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || off != u.Received {
		writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]string{"code": "INVALID_INPUT", "message": "The chunk's offset must be the bytes received so far."},
			"received": u.Received})
		return
	}
	f, err := os.OpenFile(s.partPath(u.ID), os.O_WRONLY|os.O_APPEND, fileMode)
	if err != nil {
		s.fail(w, r, notFound())
		return
	}
	n, err := io.Copy(f, io.LimitReader(r.Body, u.Size-u.Received+int64(one)))
	cerr := f.Close()
	if err == nil {
		err = cerr
	}
	if err == nil && u.Received+n > u.Size {
		_ = os.Truncate(s.partPath(u.ID), u.Received)
		s.fail(w, r, invalid("The chunk runs past the size the upload started with."))
		return
	}
	if err != nil {
		_ = os.Truncate(s.partPath(u.ID), u.Received)
		s.fail(w, r, err)
		return
	}
	// The chunk is on disk: record it even if the client has gone, and if the record
	// can't be written, take the chunk off again, so the file always holds exactly the
	// bytes the record counts and a retry at the same offset appends them once.
	if _, err := s.c.DB.ExecContext(context.WithoutCancel(r.Context()), `UPDATE uploads SET received_bytes = $2, updated_at = $3 WHERE id = $1`, u.ID, u.Received+n, s.now()); err != nil {
		_ = os.Truncate(s.partPath(u.ID), u.Received)
		s.fail(w, r, err)
		return
	}
	u.Received += n
	writeJSON(w, http.StatusOK, uploadView(u))
}

// finishUpload makes the received file an unsaved document (no source file). Save then
// asks for a matter.
func (s *Server) finishUpload(w http.ResponseWriter, r *http.Request, v viewer) {
	defer s.lockUpload(r.PathValue("upload_id"))()
	ctx := r.Context()
	u, err := s.uploadFor(r, v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if u.Received != u.Size {
		writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]string{"code": "INVALID_INPUT", "message": "Some of the file hasn't arrived yet."},
			"received": u.Received})
		return
	}
	if !isPDF(s.partPath(u.ID)) {
		s.dropUpload(r, u.ID)
		s.fail(w, r, invalid("That file is not a PDF."))
		return
	}
	d, err := s.newDoc(ctx, docRow{UserID: v.UserID, Name: u.Name, Origin: "upload"}, s.partPath(u.ID))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.c.DB.ExecContext(ctx, `DELETE FROM uploads WHERE id = $1`, u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, d.view())
}

func (s *Server) abortUpload(w http.ResponseWriter, r *http.Request, v viewer) {
	defer s.lockUpload(r.PathValue("upload_id"))()
	u, err := s.uploadFor(r, v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.dropUpload(r, u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"upload_id": u.ID, "aborted": true})
}

func (s *Server) dropUpload(r *http.Request, id string) {
	_, _ = s.c.DB.ExecContext(r.Context(), `DELETE FROM uploads WHERE id = $1`, id)
	_ = os.Remove(s.partPath(id))
}
