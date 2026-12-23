package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Autosave (docs/contracts/host-api.md, Documents): the module runs in a sandboxed frame
// that can't show a leave-page prompt, so the app keeps unsaved work here. New page bytes
// go into the working copy (PUT /documents/{id}/working) without writing a version of
// the core file; pending edits the app hasn't applied yet go into the document's draft,
// a JSON file beside the working copy that the server keeps as it came and never reads.
// Save and Save As remove the draft.

const draftFile = "draft.json"

func (s *Server) draftPath(id string) string { return filepath.Join(s.docDir(id), draftFile) }

// draftTime is when the document's draft was last written, or false when it has none.
func (s *Server) draftTime(id string) (time.Time, bool) {
	info, err := os.Stat(s.draftPath(id))
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime(), true
}

// withDraft marks whether the document has a draft, for its view.
func (s *Server) withDraft(d docRow) docRow {
	_, d.HasDraft = s.draftTime(d.ID)
	return d
}

// dropDraft removes a document's draft (after Save or Save As).
func (s *Server) dropDraft(id string) error {
	if err := os.Remove(s.draftPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// putWorking puts the body's PDF bytes in the document's working copy and marks it dirty.
// No version of the core file is written; Save does that. An empty body only marks it
// dirty.
func (s *Server) putWorking(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	defer s.docLocks.lock(r.PathValue("id"), s.docWaiting)()
	d, err := s.docFor(ctx, v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	src, err := s.receiveBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if src == "" {
		// An empty body marks the working copy as it is as unsaved work: a document made
		// in the app, or an op output, whose bytes are already here.
		if from := r.URL.Query().Get("recovery_from"); from != "" {
			if d.FileID.Valid || from == d.ID {
				s.fail(w, r, invalid("Choose a separate unsaved output to recover."))
				return
			}
			source, err := s.docFor(ctx, v, from)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			d.RecoveryFileID, d.RecoveryVersionID = source.FileID, source.VersionID
			if !source.FileID.Valid {
				d.RecoveryFileID, d.RecoveryVersionID = source.RecoveryFileID, source.RecoveryVersionID
			}
		}
		if d, err = s.markUnsaved(ctx, d); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, s.withDraft(d).view())
		return
	}
	if d, err = s.replaceWorking(ctx, d, src); err != nil {
		removeIf(src)
		s.fail(w, r, err)
		return
	}
	// drop_draft=1: the new bytes hold the draft's edits (the app applied them), so the
	// draft goes in the same request, under the same lock, and recovery never finds the
	// new bytes with the old edits beside them.
	if r.URL.Query().Get("drop_draft") == "1" {
		if err := s.dropDraft(d.ID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, s.withDraft(d).view())
}

// markUnsaved marks a document's working copy as holding unsaved work, bytes unchanged.
func (s *Server) markUnsaved(ctx context.Context, d docRow) (docRow, error) {
	if _, err := s.c.DB.ExecContext(ctx, `UPDATE workspace_documents SET dirty = true, last_used_at = $2,
 recovery_file_id = $3, recovery_version_id = $4 WHERE id = $1`, d.ID, s.now(), d.RecoveryFileID, d.RecoveryVersionID); err != nil {
		return docRow{}, err
	}
	d.Dirty = true
	return d, nil
}

// claimRecovery serializes browser restores. An explicit takeover can replace
// a claim left behind after a browser crash.
func (s *Server) claimRecovery(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx, id := r.Context(), r.PathValue("id")
	tabID := r.URL.Query().Get("tab_id")
	if tabID == "" {
		s.fail(w, r, invalid("Name the browser tab (tab_id)."))
		return
	}
	sum := sha256.Sum256([]byte(tabID))
	tab := hex.EncodeToString(sum[:])
	if r.Method == http.MethodDelete {
		_, err := s.c.DB.ExecContext(ctx, `UPDATE workspace_documents SET recovery_claim = NULL
 WHERE id = $1 AND user_id = $2 AND recovery_claim = $3`, id, v.UserID, tab)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"released": true})
		return
	}
	if _, err := s.docFor(ctx, v, id); err != nil {
		s.fail(w, r, err)
		return
	}
	var claimed string
	err := s.c.DB.QueryRowContext(ctx, `UPDATE workspace_documents SET recovery_claim = $3
 WHERE id = $1 AND user_id = $2 AND (recovery_claim IS NULL OR recovery_claim = $3 OR $4)
 RETURNING id`, id, v.UserID, tab, r.URL.Query().Get("take_over") == "1").Scan(&claimed)
	if errors.Is(err, sql.ErrNoRows) {
		err = conflict("RECOVERY_CLAIMED", "This unsaved document is open in another tab.")
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": claimed})
}

// getDraft answers the document's draft, or null when it has none.
func (s *Server) getDraft(w http.ResponseWriter, r *http.Request, v viewer) {
	d, err := s.docFor(r.Context(), v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	b, err := os.ReadFile(s.draftPath(d.ID))
	if errors.Is(err, os.ErrNotExist) {
		writeJSON(w, http.StatusOK, map[string]any{"draft": nil, "updated_at": nil})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	at, _ := s.draftTime(d.ID)
	writeJSON(w, http.StatusOK, map[string]any{"draft": json.RawMessage(b), "updated_at": at.UTC().Format(time.RFC3339)})
}

// putDraft stores the body (any JSON, at most max_input_mb) as the document's draft.
func (s *Server) putDraft(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	defer s.docLocks.lock(r.PathValue("id"), s.docWaiting)()
	d, err := s.docFor(ctx, v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit := s.maxInput(s.settings(ctx))
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+int64(one)))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if int64(len(body)) > limit {
		s.fail(w, r, errTooLarge)
		return
	}
	body = bytes.TrimSpace(body)
	if len(body) == zero || !json.Valid(body) {
		s.fail(w, r, invalid("The draft must be JSON."))
		return
	}
	// Written beside and then moved over the old draft, so a reader never sees half of one.
	tmp := s.draftPath(d.ID) + ".new"
	if err := os.WriteFile(tmp, body, fileMode); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := os.Rename(tmp, s.draftPath(d.ID)); err != nil {
		_ = os.Remove(tmp)
		s.fail(w, r, err)
		return
	}
	at, _ := s.draftTime(d.ID)
	writeJSON(w, http.StatusOK, map[string]any{"id": d.ID, "has_draft": true, "updated_at": at.UTC().Format(time.RFC3339)})
}

// deleteDraft removes the document's draft.
func (s *Server) deleteDraft(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	defer s.docLocks.lock(r.PathValue("id"), s.docWaiting)()
	d, err := s.docFor(ctx, v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.dropDraft(d.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": d.ID, "has_draft": false})
}

// unsavedCopy is the viewer's working copy of a file version that still holds unsaved
// work (new bytes or a draft), most recently used first, so opening the file again
// brings that work back instead of a clean copy. It answers false when there is none.
func (s *Server) unsavedCopy(ctx context.Context, v viewer, fileID, versionID string) (docRow, bool, error) {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT `+docColumns+` FROM workspace_documents
 WHERE user_id = $1 AND ((file_id = $2 AND version_id = $3) OR (recovery_file_id = $2 AND recovery_version_id = $3))
 ORDER BY (recovery_file_id IS NOT NULL) DESC, last_used_at DESC, id DESC LIMIT $4`, v.UserID, fileID, versionID, listCap)
	if err != nil {
		return docRow{}, false, err
	}
	var docs []docRow
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			rows.Close()
			return docRow{}, false, err
		}
		docs = append(docs, d)
	}
	if err := closeRows(rows); err != nil {
		return docRow{}, false, err
	}
	for _, d := range docs {
		if !d.Dirty {
			if _, ok := s.draftTime(d.ID); !ok {
				continue
			}
		}
		got, err := s.docFor(ctx, v, d.ID)
		if err != nil {
			if isNotFound(err) {
				continue
			}
			return docRow{}, false, err
		}
		return s.withDraft(got), true, nil
	}
	return docRow{}, false, nil
}

// isNotFound reports the module's 404, or a core 403 or 404 (which the module answers as 404).
func isNotFound(err error) bool {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.Status == http.StatusNotFound
	}
	return isCoreStatus(err, http.StatusNotFound) || isCoreStatus(err, http.StatusForbidden)
}

// --- Print ---

// A print token stands for one PDF copy in tmp/ that a new browser tab opens for the
// browser's print dialog. The tab can't send the context header, so the token is the
// credential: it is random, used once, and made for the viewer who asked. Each viewer
// keeps at most printTokensKept; a newer one drops their oldest. Unused copies left in
// tmp/ go with the work folder's retention.
var printTokensKept = one << two // 4

type printCopy struct {
	user string
	path string
	name string
}

type printStore struct {
	mu     sync.Mutex
	copies map[string]printCopy
	order  map[string][]string // per viewer, oldest first
}

func (p *printStore) add(user, path, name string) (string, error) {
	raw := make([]byte, one<<5) // 32 random bytes
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(raw)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.copies == nil {
		p.copies = map[string]printCopy{}
		p.order = map[string][]string{}
	}
	p.copies[tok] = printCopy{user: user, path: path, name: name}
	p.order[user] = append(p.order[user], tok)
	for len(p.order[user]) > printTokensKept {
		old := p.order[user][zero]
		p.order[user] = p.order[user][one:]
		if c, ok := p.copies[old]; ok {
			_ = os.Remove(c.path)
			delete(p.copies, old)
		}
	}
	return tok, nil
}

// take removes the token and answers its copy, once.
func (p *printStore) take(tok string) (printCopy, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.copies[tok]
	if !ok {
		return printCopy{}, false
	}
	delete(p.copies, tok)
	list := p.order[c.user]
	for i, t := range list {
		if t == tok {
			p.order[c.user] = append(list[:i:i], list[i+one:]...)
			break
		}
	}
	if len(p.order[c.user]) == zero {
		delete(p.order, c.user)
	}
	return c, true
}

func (s *Server) printURL(tok string) string { return prefix + "/api/print/" + tok }

// printDocument makes a print token for a copy of the document's working copy.
func (s *Server) printDocument(w http.ResponseWriter, r *http.Request, v viewer) {
	d, err := s.docFor(r.Context(), v, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in, err := os.Open(s.docPath(d.ID))
	if err != nil {
		s.fail(w, r, notFound())
		return
	}
	dst := s.tmpFile()
	_, _, err = writeLimited(dst, in, s.maxInput(s.settings(r.Context())))
	in.Close()
	if err != nil {
		removeIf(dst)
		s.fail(w, r, err)
		return
	}
	s.answerPrint(w, r, v, dst, d.Name)
}

// printBytes makes a print token for the body's PDF bytes (an unsaved document the app
// holds in memory).
func (s *Server) printBytes(w http.ResponseWriter, r *http.Request, v viewer) {
	src, err := s.receiveBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if src == "" {
		s.fail(w, r, invalid("Send the PDF to print."))
		return
	}
	s.answerPrint(w, r, v, src, cleanName(r.URL.Query().Get("name"), "document.pdf"))
}

func (s *Server) answerPrint(w http.ResponseWriter, r *http.Request, v viewer, path, name string) {
	tok, err := s.prints.add(v.UserID, path, name)
	if err != nil {
		removeIf(path)
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"url": s.printURL(tok)})
}

// servePrint serves a print token's PDF once, inline, to the new tab.
func (s *Server) servePrint(w http.ResponseWriter, r *http.Request) {
	c, ok := s.prints.take(r.PathValue("token"))
	if !ok {
		s.fail(w, r, notFound())
		return
	}
	defer removeIf(c.path)
	f, err := os.Open(c.path)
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
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Disposition", "inline; filename*=UTF-8''"+url.PathEscape(c.name))
	// Served whole: the tab reads it once, so a range request would find the token gone.
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), decimal))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}
