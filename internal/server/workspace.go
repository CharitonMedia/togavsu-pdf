package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Work folder layout (PRD section 4): docs/<workspace id>/, jobs/<job id>/, tmp/.
const (
	docsDir = "docs"
	jobsDir = "jobs"
	tmpDir  = "tmp"
	docFile = "document.pdf"
)

// docRow is one workspace document: a working copy that belongs to one viewer.
type docRow struct {
	ID           string
	UserID       string
	MatterID     sql.NullString
	FileID       sql.NullString
	VersionID    sql.NullString
	Name         string
	Size         int64
	SHA256       string
	AttorneyOnly bool
	Dirty        bool
	Origin       string
	CreatedAt    time.Time
	LastUsedAt   time.Time
	// HasDraft is set by withDraft: the document has autosaved edits (autosave.go).
	HasDraft          bool
	RecoveryFileID    sql.NullString
	RecoveryVersionID sql.NullString
}

// docView is a document as the API answers it.
type docView struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Size         int64   `json:"size"`
	MatterID     *string `json:"matter_id"`
	FileID       *string `json:"file_id"`
	VersionID    *string `json:"version_id"`
	AttorneyOnly bool    `json:"attorney_only"`
	Origin       string  `json:"origin"`
	Dirty        bool    `json:"dirty"`
	HasDraft     bool    `json:"has_draft"`
	SHA256       string  `json:"sha256"`
	LastUsedAt   string  `json:"last_used_at"`
}

func nullable(n sql.NullString) *string {
	if !n.Valid {
		return nil
	}
	v := n.String
	return &v
}

func (d docRow) view() docView {
	return docView{ID: d.ID, Name: d.Name, Size: d.Size, MatterID: nullable(d.MatterID), FileID: nullable(d.FileID),
		VersionID: nullable(d.VersionID), AttorneyOnly: d.AttorneyOnly, Origin: d.Origin, Dirty: d.Dirty, HasDraft: d.HasDraft, SHA256: d.SHA256,
		LastUsedAt: d.LastUsedAt.UTC().Format(time.RFC3339)}
}

func (s *Server) docDir(id string) string  { return filepath.Join(s.c.WorkRoot, docsDir, id) }
func (s *Server) docPath(id string) string { return filepath.Join(s.docDir(id), docFile) }

const docColumns = `id, user_id, matter_id, file_id, version_id, name, size_bytes, sha256, attorney_only, dirty, origin, created_at, last_used_at, recovery_file_id, recovery_version_id`

func scanDoc(sc interface{ Scan(...any) error }) (docRow, error) {
	var d docRow
	err := sc.Scan(&d.ID, &d.UserID, &d.MatterID, &d.FileID, &d.VersionID, &d.Name, &d.Size, &d.SHA256, &d.AttorneyOnly, &d.Dirty, &d.Origin, &d.CreatedAt, &d.LastUsedAt, &d.RecoveryFileID, &d.RecoveryVersionID)
	return d, err
}

// docFor is the viewer's document id, checked again with the core before any path is
// used: it must be the viewer's own, and the viewer must still reach its core file (or
// its matter). Anything else is 404. It marks the document used.
func (s *Server) docFor(ctx context.Context, v viewer, id string) (docRow, error) {
	d, err := scanDoc(s.c.DB.QueryRowContext(ctx, `SELECT `+docColumns+` FROM workspace_documents WHERE id = $1 AND user_id = $2`, id, v.UserID))
	if errors.Is(err, sql.ErrNoRows) {
		return docRow{}, notFound()
	}
	if err != nil {
		return docRow{}, err
	}
	if err := s.coreAccess(ctx, v, d); err != nil {
		return docRow{}, err
	}
	if _, err := os.Stat(s.docPath(d.ID)); err != nil {
		return docRow{}, notFound()
	}
	if err := s.touch(ctx, d.ID); err != nil {
		return docRow{}, err
	}
	return d, nil
}

// coreAccess checks that the viewer still reaches the document's core file, or its
// matter when it has no file yet.
func (s *Server) coreAccess(ctx context.Context, v viewer, d docRow) error {
	var err error
	switch {
	case d.FileID.Valid:
		_, err = s.getFile(ctx, v.Token, d.FileID.String)
	case d.RecoveryFileID.Valid:
		var source coreFile
		source, err = s.getFile(ctx, v.Token, d.RecoveryFileID.String)
		if err == nil && source.TrashedAt != nil {
			return notFound()
		}
	case d.MatterID.Valid:
		_, err = s.getMatter(ctx, v.Token, d.MatterID.String)
	}
	return err
}

// touch marks a document used now, so retention counts from its last use. While the
// module is quiet for a backup a read skips the mark rather than wait for the backup.
func (s *Server) touch(ctx context.Context, id string) error {
	if ctx.Value(heldKey{}) == nil && s.q.Quiet() {
		return nil
	}
	done, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer done()
	res, err := s.c.DB.ExecContext(ctx, `UPDATE workspace_documents SET last_used_at = $2 WHERE id = $1`, id, s.now())
	if err != nil {
		return err
	}
	// The retention sweep removed it after it expired: it is gone for this request too.
	if n, err := res.RowsAffected(); err == nil && n == zero64 {
		return notFound()
	}
	return nil
}

// newDoc moves a finished file at src into a new document folder and records it. src
// must already be in the work folder. When it fails, the file is back at src (an
// upload can then finish again without sending its bytes again).
func (s *Server) newDoc(ctx context.Context, d docRow, src string) (docRow, error) {
	if d.ID == "" {
		d.ID = s.newID()
	}
	// Held until the row exists, so the retention sweep never takes this folder for an
	// orphan.
	s.docMu.RLock()
	defer s.docMu.RUnlock()
	if err := os.MkdirAll(s.docDir(d.ID), dirMode); err != nil {
		return docRow{}, err
	}
	if err := os.Rename(src, s.docPath(d.ID)); err != nil {
		_ = os.RemoveAll(s.docDir(d.ID))
		return docRow{}, err
	}
	undo := func() {
		_ = os.Rename(s.docPath(d.ID), src)
		_ = os.RemoveAll(s.docDir(d.ID))
	}
	size, sum, err := fileSum(s.docPath(d.ID))
	if err != nil {
		undo()
		return docRow{}, err
	}
	d.Size, d.SHA256 = size, sum
	if s.docPlaced != nil {
		s.docPlaced(d.ID)
	}
	now := s.now()
	d.CreatedAt, d.LastUsedAt = now, now
	_, err = s.c.DB.ExecContext(ctx, `
INSERT INTO workspace_documents (`+docColumns+`)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		d.ID, d.UserID, d.MatterID, d.FileID, d.VersionID, d.Name, d.Size, d.SHA256, d.AttorneyOnly, d.Dirty, d.Origin, d.CreatedAt, d.LastUsedAt, d.RecoveryFileID, d.RecoveryVersionID)
	if err != nil {
		undo()
		return docRow{}, err
	}
	return d, nil
}

// isPDF reports whether the file at path starts like a PDF.
func isPDF(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(pdfMagic))
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	return bytes.Equal(head, []byte(pdfMagic))
}

// tmpFile is a new file name in tmp/.
func (s *Server) tmpFile() string { return filepath.Join(s.c.WorkRoot, tmpDir, s.newID()) }

// --- Pickers ---

// listMatters lists matters the viewer can see (query filters by number or name).
func (s *Server) listMatters(w http.ResponseWriter, r *http.Request, v viewer) {
	q := url.Values{}
	if t := strings.TrimSpace(r.URL.Query().Get("query")); t != "" {
		q.Set("q", t)
	}
	ms, err := listAll[coreMatter](r.Context(), s, "/api/v1/matters", q, v.Token, listCap)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]map[string]string, zero, len(ms))
	for _, m := range ms {
		out = append(out, map[string]string{"id": m.ID, "number": m.Number, "name": m.Name})
	}
	writeJSON(w, http.StatusOK, out)
}

// fileEntry is one file in the matter file picker.
type fileEntry struct {
	FileID       string `json:"file_id"`
	VersionID    string `json:"version_id"`
	Name         string `json:"name"`
	Size         int64  `json:"size"`
	AttorneyOnly bool   `json:"attorney_only"`
	UpdatedAt    string `json:"updated_at"`
}

// matterFiles lists the files on a matter the viewer can see; pdfOnly keeps PDFs.
func (s *Server) matterFiles(ctx context.Context, v viewer, matterID string, pdfOnly bool) ([]fileEntry, error) {
	if _, err := s.getMatter(ctx, v.Token, matterID); err != nil {
		return nil, err
	}
	fs, err := listAll[coreFile](ctx, s, "/api/v1/files", url.Values{"matter_id": {matterID}}, v.Token, listCap)
	if err != nil {
		return nil, err
	}
	out := []fileEntry{}
	for _, f := range fs {
		if f.TrashedAt != nil {
			continue
		}
		if pdfOnly && !strings.EqualFold(f.Extension, "pdf") && !strings.HasSuffix(strings.ToLower(f.Name), ".pdf") {
			continue
		}
		e := fileEntry{FileID: f.ID, Name: f.Name, AttorneyOnly: f.AttorneyOnly, UpdatedAt: f.UpdatedAt}
		if e.UpdatedAt == "" {
			e.UpdatedAt = f.CreatedAt
		}
		if f.CurrentVersionID != nil {
			e.VersionID = *f.CurrentVersionID
		}
		out = append(out, e)
	}
	// Sizes come from each file's current version.
	for i := range out {
		if ver, err := s.fileVersion(ctx, v.Token, coreFile{ID: out[i].FileID, CurrentVersionID: strPtr(out[i].VersionID)}, ""); err == nil {
			out[i].Size = ver.SizeBytes
			out[i].VersionID = ver.ID
		}
	}
	return out, nil
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// listMatterFiles lists a matter's files: type=pdf keeps the PDFs, and no type (or
// type=all) lists every file the viewer can see.
func (s *Server) listMatterFiles(w http.ResponseWriter, r *http.Request, v viewer) {
	pdfOnly := r.URL.Query().Get("type") == "pdf"
	out, err := s.matterFiles(r.Context(), v, r.PathValue("matter_id"), pdfOnly)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// --- Documents ---

type openInput struct {
	FileID    string `json:"file_id"`
	VersionID string `json:"version_id"`
}

// openDocument downloads a matter PDF's version into the work folder as the viewer and
// makes a workspace document for them. The core decides whether the viewer may read it.
func (s *Server) openDocument(w http.ResponseWriter, r *http.Request, v viewer) {
	var in openInput
	if err := readJSON(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.TrimSpace(in.FileID) == "" {
		s.fail(w, r, invalid("Name the file to open (file_id)."))
		return
	}
	d, reused, err := s.openFile(r.Context(), v, in.FileID, in.VersionID, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	s.done(w, r, status, d.ID, s.withDraft(d).view())
}

// openFile opens a file version as a working copy. With reuse, when the viewer already
// has a working copy of that version with unsaved work (autosave.go), it answers that
// one (reused) so the work comes back. Without it (the agent API, whose file id names
// the saved version) it always opens a fresh copy, so an op never reads or changes the
// viewer's unsaved work.
func (s *Server) openFile(ctx context.Context, v viewer, fileID, versionID string, reuse bool) (docRow, bool, error) {
	f, err := s.getFile(ctx, v.Token, fileID)
	if err != nil {
		return docRow{}, false, err
	}
	if f.TrashedAt != nil {
		return docRow{}, false, notFound()
	}
	ver, err := s.fileVersion(ctx, v.Token, f, versionID)
	if err != nil {
		return docRow{}, false, err
	}
	if reuse {
		if d, ok, err := s.unsavedCopy(ctx, v, f.ID, ver.ID); err != nil || ok {
			return d, ok, err
		}
	}
	st := s.settings(ctx)
	limit := s.maxInput(st)
	if ver.SizeBytes > limit {
		return docRow{}, false, errTooLarge
	}
	tmp := s.tmpFile()
	if _, _, err := s.downloadVersion(ctx, v.Token, f.ID, ver.ID, tmp, limit); err != nil {
		return docRow{}, false, err
	}
	if !isPDF(tmp) {
		_ = os.Remove(tmp)
		return docRow{}, false, invalid("That file is not a PDF.")
	}
	d := docRow{UserID: v.UserID, FileID: sql.NullString{String: f.ID, Valid: true}, VersionID: sql.NullString{String: ver.ID, Valid: true},
		Name: f.Name, AttorneyOnly: f.AttorneyOnly, Origin: "file"}
	if m := f.matter(); m != "" {
		d.MatterID = sql.NullString{String: m, Valid: true}
	}
	nd, err := s.newDoc(ctx, d, tmp)
	if err != nil {
		_ = os.Remove(tmp)
	}
	return nd, false, err
}

// listDocuments lists the viewer's open documents, last used first.
func (s *Server) listDocuments(w http.ResponseWriter, r *http.Request, v viewer) {
	out, err := s.recentDocs(r.Context(), v, listCap)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) recentDocs(ctx context.Context, v viewer, limit int) ([]docView, error) {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT `+docColumns+` FROM workspace_documents WHERE user_id = $1 ORDER BY last_used_at DESC LIMIT $2`, v.UserID, limit)
	if err != nil {
		return nil, err
	}
	var docs []docRow
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		docs = append(docs, d)
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	// A document whose file or matter the viewer no longer reaches (trashed or deleted
	// since it was opened) is left out, as docFor refuses it; listing marks nothing
	// used.
	out := []docView{}
	for _, d := range docs {
		if err := s.coreAccess(ctx, v, d); err != nil {
			if isNotFound(err) {
				continue
			}
			return nil, err
		}
		out = append(out, s.withDraft(d).view())
	}
	return out, nil
}

func (s *Server) getDocument(w http.ResponseWriter, r *http.Request, v viewer) {
	d, err := s.docFor(r.Context(), v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.URL.Query().Get("recover") == "1" && d.FileID.Valid && d.VersionID.Valid {
		recovered, found, err := s.unsavedCopy(r.Context(), v, d.FileID.String, d.VersionID.String)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if found {
			d = recovered
		}
	}
	writeJSON(w, http.StatusOK, s.withDraft(d).view())
}

// readDocumentContent serves the working copy, whole or by HTTP Range (the large
// document lane reads byte ranges).
func (s *Server) readDocumentContent(w http.ResponseWriter, r *http.Request, v viewer) {
	d, err := s.docFor(r.Context(), v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f, err := os.Open(s.docPath(d.ID))
	if err != nil {
		s.fail(w, r, notFound())
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", "inline; filename*=UTF-8''"+url.PathEscape(d.Name))
	http.ServeContent(w, r, "", info.ModTime(), f)
}

// receiveBody writes a raw request body for a document into tmp/, at most the
// max_input_mb setting, and checks it is a PDF. An empty body returns "".
func (s *Server) receiveBody(r *http.Request) (string, error) {
	st := s.settings(r.Context())
	tmp := s.tmpFile()
	n, _, err := writeLimited(tmp, r.Body, s.maxInput(st))
	if err != nil {
		return "", err
	}
	if n == zero64 {
		_ = os.Remove(tmp)
		return "", nil
	}
	if !isPDF(tmp) {
		_ = os.Remove(tmp)
		return "", invalid("The body is not a PDF.")
	}
	return tmp, nil
}

// replaceWorking puts new bytes in a document's working copy.
func (s *Server) replaceWorking(ctx context.Context, d docRow, src string) (docRow, error) {
	if src == "" {
		return d, nil
	}
	if err := os.Rename(src, s.docPath(d.ID)); err != nil {
		return docRow{}, err
	}
	size, sum, err := fileSum(s.docPath(d.ID))
	if err != nil {
		return docRow{}, err
	}
	d.Size, d.SHA256, d.Dirty = size, sum, true
	_, err = s.c.DB.ExecContext(ctx, `UPDATE workspace_documents SET size_bytes = $2, sha256 = $3, dirty = true, last_used_at = $4 WHERE id = $1`, d.ID, size, sum, s.now())
	return d, err
}

// newerVersion says which version stands in the way of a Save: the "details" of a
// NEWER_VERSION refusal.
type newerVersion struct {
	VersionID   string `json:"version_id"`
	Number      int    `json:"number"`
	SavedAt     string `json:"saved_at"`
	SavedBy     string `json:"saved_by"`
	SavedByName string `json:"saved_by_name"`
}

// checkNewerVersion refuses a Save when the file has a newer version than the one this
// document was opened from or last saved as. Naming that version (replace, the save's
// replace_version) allows it, unless yet another version came in since. A version that
// already holds the bytes being saved (sum) stands in nobody's way. The caller holds the
// file's lock.
func (s *Server) checkNewerVersion(ctx context.Context, v viewer, f coreFile, d docRow, sum, replace string) error {
	if !d.VersionID.Valid || f.CurrentVersionID == nil || *f.CurrentVersionID == "" ||
		*f.CurrentVersionID == d.VersionID.String || *f.CurrentVersionID == replace {
		return nil
	}
	cur, err := s.fileVersion(ctx, v.Token, f, "")
	if err != nil {
		return err
	}
	if cur.SHA256 != "" && cur.SHA256 == sum {
		return nil
	}
	return &apiError{Status: http.StatusConflict, Code: "NEWER_VERSION",
		Msg: "This file has a newer version than the one you opened. Nothing was saved. Use Save As to keep both, or save again with replace_version set to the newer version's id to save on top of it.",
		Details: newerVersion{VersionID: cur.ID, Number: cur.Number, SavedAt: cur.CreatedAt, SavedBy: cur.SavedBy,
			SavedByName: s.userNames(ctx, v.Token)[cur.SavedBy]}}
}

// saveDocument writes the working copy (with the body's new bytes, if any) as a new
// version of the document's core file. The version the viewer opened never changes. When
// the file has a newer version than that one, it changes nothing and says so
// (checkNewerVersion).
// It holds the document's lock throughout, as Save As does.
func (s *Server) saveDocument(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	defer s.docLocks.lock(r.PathValue("id"), s.docWaiting)()
	d, err := s.docFor(ctx, v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !d.FileID.Valid {
		s.fail(w, r, conflict("SAVE_AS_REQUIRED", "This document has no file on a matter yet. Use Save As and pick the matter."))
		return
	}
	src, err := s.receiveBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sum := d.SHA256
	if src != "" {
		if _, sum, err = fileSum(src); err != nil {
			removeIf(src)
			s.fail(w, r, err)
			return
		}
	}
	defer s.fileLocks.lock(d.FileID.String, nil)()
	replace := r.URL.Query().Get("replace_version")
	f, err := s.getFile(ctx, v.Token, d.FileID.String)
	if err == nil {
		err = s.checkNewerVersion(ctx, v, f, d, sum, replace)
	}
	if err != nil {
		removeIf(src)
		s.fail(w, r, err)
		return
	}
	if d, err = s.replaceWorking(ctx, d, src); err != nil {
		removeIf(src)
		s.fail(w, r, err)
		return
	}
	// When the request carried baked bytes, the app already applied its pending edits
	// into the working copy above: drop the draft before the version write so a failed
	// write can't leave a stale draft to resurrect over the saved bytes. For an empty-body
	// save (working copy untouched), drop the draft only after the version write succeeds.
	if src != "" {
		if err := s.dropDraft(d.ID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	// Someone can still add a version elsewhere in Togavsu while these bytes are staged, so
	// the file is read once more right before the version is written. The work is kept in
	// the working copy, still marked unsaved.
	ver, err := s.reuseOrAddVersion(ctx, v, f, d, src, func() error {
		now, err := s.getFile(ctx, v.Token, f.ID)
		if err != nil {
			return err
		}
		return s.checkNewerVersion(ctx, v, now, d, sum, replace)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.docPublished != nil {
		s.docPublished(d.ID)
	}
	if _, err := s.c.DB.ExecContext(ctx, `UPDATE workspace_documents SET version_id = $2, dirty = false WHERE id = $1`, d.ID, ver.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	if src == "" {
		if err := s.dropDraft(d.ID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.done(w, r, http.StatusOK, d.ID, map[string]string{"id": d.ID, "file_id": f.ID, "version_id": ver.ID})
}

// reuseOrAddVersion writes the working copy as a new version of f, unless the file's
// current version already holds the same bytes, in which case it returns that version.
// That keeps one save to one version (a retry after a failed write, or saving unchanged
// bytes twice, adds nothing) while still writing a new version when reverting to an
// older version's bytes. An empty body (src "") always writes a new version, as the
// documents contract says. The caller holds the document's lock.
func (s *Server) reuseOrAddVersion(ctx context.Context, v viewer, f coreFile, d docRow, src string, check func() error) (coreVersion, error) {
	if src != "" && d.SHA256 != "" {
		if cur, err := s.fileVersion(ctx, v.Token, f, ""); err == nil && cur.SHA256 != "" && cur.SHA256 == d.SHA256 {
			return cur, nil
		}
	}
	return s.addVersion(ctx, v.Token, f, s.docPath(d.ID), check)
}

// saveDocumentAs publishes the working copy (with the body's new bytes, if any) as a new
// core file on the matter the viewer picked. The new file is attorney-only when the
// source was. The document then stands for the new file.
func (s *Server) saveDocumentAs(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	defer s.docLocks.lock(r.PathValue("id"), s.docWaiting)()
	d, err := s.docFor(ctx, v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	matterID := strings.TrimSpace(r.URL.Query().Get("matter_id"))
	if matterID == "" {
		s.fail(w, r, invalid("Pick the matter to save on (matter_id)."))
		return
	}
	if _, err := s.getMatter(ctx, v.Token, matterID); err != nil {
		s.fail(w, r, err)
		return
	}
	name := cleanName(r.URL.Query().Get("name"), d.Name)
	src, err := s.receiveBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if d, err = s.replaceWorking(ctx, d, src); err != nil {
		removeIf(src)
		s.fail(w, r, err)
		return
	}
	// When the request carried baked bytes, drop the draft before publishing so a failed
	// publish can't leave a stale draft to resurrect over the saved bytes. For an
	// empty-body Save As, drop the draft only after the publish succeeds.
	if src != "" {
		if err := s.dropDraft(d.ID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	f, err := s.publishFile(ctx, v.Token, matterID, name, s.docPath(d.ID), d.AttorneyOnly)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.docPublished != nil {
		s.docPublished(d.ID)
	}
	ver := ""
	if f.CurrentVersionID != nil {
		ver = *f.CurrentVersionID
	}
	if _, err := s.c.DB.ExecContext(ctx, `
UPDATE workspace_documents SET file_id = $2, version_id = NULLIF($3, ''), matter_id = $4, name = $5, origin = 'file', dirty = false,
 recovery_file_id = NULL, recovery_version_id = NULL
 WHERE id = $1`, d.ID, f.ID, ver, matterID, name); err != nil {
		s.fail(w, r, err)
		return
	}
	if src == "" {
		if err := s.dropDraft(d.ID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.done(w, r, http.StatusCreated, d.ID, map[string]string{"id": d.ID, "file_id": f.ID, "version_id": ver})
}

// cleanName is a file name a person or a job gave, with a .pdf extension and no folder.
func cleanName(name, fallback string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	name = filepath.Base(name)
	if name == "" || name == "." || name == "/" {
		name = fallback
	}
	if name == "" {
		name = "document.pdf"
	}
	if !strings.HasSuffix(strings.ToLower(name), ".pdf") {
		name += ".pdf"
	}
	return name
}

func removeIf(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

// closeDocument removes the working copy and its record.
func (s *Server) closeDocument(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	id := r.PathValue("id")
	var owner string
	err := s.c.DB.QueryRowContext(ctx, `SELECT user_id FROM workspace_documents WHERE id = $1`, id).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != v.UserID) {
		s.fail(w, r, notFound())
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.removeDoc(ctx, id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, id, map[string]any{"id": id, "closed": true})
}

// removeDoc deletes a document's row, then its folder.
// removeExpiredDoc removes a document only if it is still unused since cutoff when the
// row is deleted: a request that used it in the meantime (touch) keeps it. The folder
// goes only with the row.
func (s *Server) removeExpiredDoc(ctx context.Context, id string, cutoff time.Time) error {
	res, err := s.c.DB.ExecContext(ctx, `DELETE FROM workspace_documents WHERE id = $1 AND last_used_at < $2`, id, cutoff)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == zero64 {
		return err
	}
	return os.RemoveAll(s.docDir(id))
}

func (s *Server) removeDoc(ctx context.Context, id string) error {
	if _, err := s.c.DB.ExecContext(ctx, `DELETE FROM workspace_documents WHERE id = $1`, id); err != nil {
		return err
	}
	return os.RemoveAll(s.docDir(id))
}
