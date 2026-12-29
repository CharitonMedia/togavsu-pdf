package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/CharitonMedia/togavsu-pdf/internal/modkit"
)

// The core API client. Every call carries the module token; a call a viewer starts also
// carries the viewer's context token, so the core answers exactly what that viewer may
// see: roles and attorney-only files are the core's, on every call.

// coreError is a non-success answer from the core, with its problem code.
type coreError struct {
	Status     int
	Code       string
	Message    string
	Path       string
	RetryAfter string
}

func (e *coreError) Error() string {
	return fmt.Sprintf("core %s: %d %s %s", e.Path, e.Status, e.Code, e.Message)
}

func isCoreStatus(err error, status int) bool {
	var ce *coreError
	return errors.As(err, &ce) && ce.Status == status
}

func readProblem(resp *http.Response, path string) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, int64(maxErrorBody)))
	var p struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.Message == "" {
		p.Message = p.Detail
	}
	return &coreError{Status: resp.StatusCode, Code: p.Code, Message: p.Message, Path: path, RetryAfter: resp.Header.Get("Retry-After")}
}

func success(code int) bool { return code >= http.StatusOK && code < http.StatusMultipleChoices }

// coreRequest sends one call to the core and returns the open response on success.
func (s *Server) coreRequest(ctx context.Context, method, path, tok string, hdr map[string]string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(s.c.Core, "/")+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.c.Token)
	if tok != "" {
		req.Header.Set(modkit.ContextHeader, tok)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Idempotency-Key", s.newID())
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := s.c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if !success(resp.StatusCode) {
		defer resp.Body.Close()
		return nil, readProblem(resp, path)
	}
	return resp, nil
}

// coreCall sends a JSON call and decodes the JSON answer into out.
func (s *Server) coreCall(ctx context.Context, method, path, tok string, body, out any) error {
	var rd io.Reader
	hdr := map[string]string{}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
		hdr["Content-Type"] = "application/json"
	}
	resp, err := s.coreRequest(ctx, method, path, tok, hdr, rd)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// listAll reads every page of a core list, at most max rows (zero for all).
func listAll[T any](ctx context.Context, s *Server, path string, q url.Values, tok string, max int) ([]T, error) {
	if q == nil {
		q = url.Values{}
	}
	var out []T
	for {
		var pg struct {
			Data []T `json:"data"`
			Page struct {
				NextCursor *string `json:"next_cursor"`
			} `json:"page"`
		}
		if err := s.coreCall(ctx, http.MethodGet, path+"?"+q.Encode(), tok, nil, &pg); err != nil {
			return nil, err
		}
		out = append(out, pg.Data...)
		if max > zero && len(out) >= max {
			return out[:max], nil
		}
		if pg.Page.NextCursor == nil || *pg.Page.NextCursor == "" {
			return out, nil
		}
		q.Set("cursor", *pg.Page.NextCursor)
	}
}

// Core records, with only the fields the module reads.

type coreFile struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Extension        string  `json:"extension"`
	MatterID         *string `json:"matter_id"`
	AttorneyOnly     bool    `json:"attorney_only"`
	CurrentVersionID *string `json:"current_version_id"`
	TrashedAt        *string `json:"trashed_at"`
	Record           bool    `json:"record"`
	UpdatedAt        string  `json:"updated_at"`
	CreatedAt        string  `json:"created_at"`
}

func (f coreFile) matter() string {
	if f.MatterID == nil {
		return ""
	}
	return *f.MatterID
}

type coreVersion struct {
	ID        string `json:"id"`
	FileID    string `json:"file_id"`
	Number    int    `json:"number"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type"`
	CreatedAt string `json:"created_at"`
	SavedBy   string `json:"saved_by"`
}

type coreMatter struct {
	ID     string `json:"id"`
	Number string `json:"number"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

func (s *Server) getFile(ctx context.Context, tok, id string) (coreFile, error) {
	var f coreFile
	err := s.coreCall(ctx, http.MethodGet, "/api/v1/files/"+url.PathEscape(id), tok, nil, &f)
	return f, err
}

func (s *Server) getMatter(ctx context.Context, tok, id string) (coreMatter, error) {
	var m coreMatter
	err := s.coreCall(ctx, http.MethodGet, "/api/v1/matters/"+url.PathEscape(id), tok, nil, &m)
	return m, err
}

func (s *Server) versions(ctx context.Context, tok, fileID string) ([]coreVersion, error) {
	return listAll[coreVersion](ctx, s, "/api/v1/files/"+url.PathEscape(fileID)+"/versions", nil, tok, zero)
}

// fileVersion returns the version named, or the file's current version for "".
func (s *Server) fileVersion(ctx context.Context, tok string, f coreFile, versionID string) (coreVersion, error) {
	vs, err := s.versions(ctx, tok, f.ID)
	if err != nil {
		return coreVersion{}, err
	}
	want := versionID
	if want == "" && f.CurrentVersionID != nil {
		want = *f.CurrentVersionID
	}
	var best coreVersion
	for _, v := range vs {
		if want != "" && v.ID == want {
			return v, nil
		}
		if want == "" && v.Number > best.Number {
			best = v
		}
	}
	if best.ID == "" {
		return coreVersion{}, notFound()
	}
	return best, nil
}

// downloadVersion streams a file version into dst and returns its size and SHA-256.
// It reads at most limit bytes and refuses a larger version.
func (s *Server) downloadVersion(ctx context.Context, tok, fileID, versionID, dst string, limit int64) (int64, string, error) {
	resp, err := s.coreRequest(ctx, http.MethodGet, "/api/v1/files/"+url.PathEscape(fileID)+"/versions/"+url.PathEscape(versionID)+"/download", tok, nil, nil)
	if err != nil {
		return zero64, "", err
	}
	defer resp.Body.Close()
	return writeLimited(dst, resp.Body, limit)
}

var zero64 = int64(zero)

// errTooLarge is a file over the max_input_mb setting.
var errTooLarge = errors.New("too large")

// writeLimited writes rd to a new file at dst, at most limit bytes, and returns the size
// and SHA-256. A larger stream leaves no file and returns errTooLarge.
func writeLimited(dst string, rd io.Reader, limit int64) (int64, string, error) {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fileMode)
	if err != nil {
		return zero64, "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(rd, limit+int64(one)))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > limit {
		err = errTooLarge
	}
	if err != nil {
		_ = os.Remove(dst)
		return zero64, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// stageUpload stages the file at path as a core upload, in the chunks the core asks
// for, without holding it in memory. It publishes nothing.
func (s *Server) stageUpload(ctx context.Context, tok, name, matterID, path string) (string, error) {
	size, sum, err := fileSum(path)
	if err != nil {
		return "", err
	}
	body := map[string]any{"file_name": name, "size_bytes": size, "sha256": sum, "media_type": pdfMedia(name)}
	if matterID != "" {
		body["matter_id"] = matterID
	}
	var up struct {
		ID         string `json:"id"`
		ChunkBytes int64  `json:"chunk_size_bytes"`
		NextOffset int64  `json:"next_offset"`
	}
	if err := s.coreCall(ctx, http.MethodPost, "/api/v1/file-uploads", tok, body, &up); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	chunk := up.ChunkBytes
	if chunk < int64(one) {
		chunk = size
	}
	for off := up.NextOffset; off < size; {
		end := min(off+chunk, size)
		hdr := map[string]string{"Content-Type": "application/octet-stream",
			"Content-Range": "bytes " + strconv.FormatInt(off, decimal) + "-" + strconv.FormatInt(end-int64(one), decimal) + "/" + strconv.FormatInt(size, decimal)}
		resp, err := s.coreRequest(ctx, http.MethodPut, "/api/v1/file-uploads/"+url.PathEscape(up.ID), tok, hdr, io.NewSectionReader(f, off, end-off))
		if err != nil {
			return "", err
		}
		var next struct {
			NextOffset int64 `json:"next_offset"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&next)
		resp.Body.Close()
		if next.NextOffset > off {
			off = next.NextOffset
		} else {
			off = end
		}
	}
	if err := s.coreCall(ctx, http.MethodPost, "/api/v1/file-uploads/"+url.PathEscape(up.ID)+"/complete", tok, map[string]any{}, nil); err != nil {
		return "", err
	}
	return up.ID, nil
}

// publishFile publishes the file at path as a new core file on matterID as the viewer.
func (s *Server) publishFile(ctx context.Context, tok, matterID, name, path string, attorneyOnly bool) (coreFile, error) {
	up, err := s.stageUpload(ctx, tok, name, matterID, path)
	if err != nil {
		return coreFile{}, err
	}
	body := map[string]any{"upload_id": up, "name": name, "matter_id": matterID}
	if attorneyOnly {
		body["attorney_only"] = true
	}
	var f coreFile
	err = s.coreCall(ctx, http.MethodPost, "/api/v1/files", tok, body, &f)
	return f, err
}

// addVersion writes the file at path as a new version of fileID as the viewer. check runs
// once the bytes are staged, right before the version is written, and can refuse it: a
// large file takes a while to stage.
func (s *Server) addVersion(ctx context.Context, tok string, f coreFile, path string, check func() error) (coreVersion, error) {
	up, err := s.stageUpload(ctx, tok, f.Name, f.matter(), path)
	if err != nil {
		return coreVersion{}, err
	}
	if err := check(); err != nil {
		return coreVersion{}, err
	}
	var v coreVersion
	err = s.coreCall(ctx, http.MethodPost, "/api/v1/files/"+url.PathEscape(f.ID)+"/versions", tok, map[string]any{"upload_id": up}, &v)
	return v, err
}

// pdfMedia is the media type the module publishes a file with: PDFs as PDFs, and the
// package side files (JSON, CSV, DAT, ZIP) by their extension.
func pdfMedia(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".pdf"):
		return "application/pdf"
	case strings.HasSuffix(lower, ".json"):
		return "application/json"
	case strings.HasSuffix(lower, ".csv"):
		return "text/csv"
	case strings.HasSuffix(lower, ".zip"):
		return "application/zip"
	case strings.HasSuffix(lower, ".txt"), strings.HasSuffix(lower, ".dat"):
		return "text/plain"
	default:
		return "application/octet-stream"
	}
}

// fileSum returns a file's size and SHA-256.
func fileSum(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return zero64, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return zero64, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}
