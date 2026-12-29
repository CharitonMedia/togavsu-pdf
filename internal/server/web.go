package server

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/CharitonMedia/togavsu-pdf/internal/modkit"
	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
)

// The web layer: who is asking, how input is read and how answers are written. Every
// screen action is a JSON endpoint under /api/ (the core serves it at /m/pdf/api/), and
// the module pages post to those same endpoints, so an agent with a context token
// reaches exactly what a person reaches.

// viewer is the person (or agent) a context token names.
type viewer struct {
	UserID   string
	Roles    []string
	MatterID string
	Token    string
}

func (v viewer) has(roles ...string) bool {
	for _, have := range v.Roles {
		for _, want := range roles {
			if have == want {
				return true
			}
		}
	}
	return false
}

// firm is a user the module serves: admin, attorney or staff. Accountants and clients
// get 404 on every page and endpoint.
func (v viewer) firm() bool { return v.has("admin", "attorney", "staff") }

func (v viewer) admin() bool { return v.has("admin") }

// IsAdmin is admin() for page templates.
func (v viewer) IsAdmin() bool { return v.admin() }

// contextToken reads the viewer's context token: the header an agent or the app sends,
// the ?context= the core puts on every frame, or a form field.
func contextToken(r *http.Request) string {
	if t := r.Header.Get(modkit.ContextHeader); t != "" {
		return t
	}
	if t := r.URL.Query().Get("context"); t != "" {
		return t
	}
	if isForm(r) {
		if err := r.ParseForm(); err == nil {
			return r.PostFormValue("context")
		}
	}
	return ""
}

func isForm(r *http.Request) bool {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return ct == "application/x-www-form-urlencoded"
}

// errNoViewer is a request with no valid context token.
var errNoViewer = errors.New("open PDF through Togavsu")

// viewer verifies the request's context token with the core.
func (s *Server) viewer(r *http.Request) (viewer, error) {
	tok := contextToken(r)
	if tok == "" {
		return viewer{}, errNoViewer
	}
	var out struct {
		UserID   string   `json:"viewer_user_id"`
		Roles    []string `json:"roles"`
		MatterID *string  `json:"matter_id"`
	}
	if err := s.coreCall(r.Context(), http.MethodPost, "/api/v1/modules/"+moduleID+"/context-tokens/verify", tok, nil, &out); err != nil {
		return viewer{}, errNoViewer
	}
	v := viewer{UserID: out.UserID, Roles: out.Roles, Token: tok}
	if out.MatterID != nil {
		v.MatterID = *out.MatterID
	}
	if v.UserID == "" {
		return viewer{}, errNoViewer
	}
	return v, nil
}

// apiError is a refusal the module decides, with its HTTP status and a code
// (PathOpErrorCode where one fits).
type apiError struct {
	Status int
	Code   string
	Msg    string
	// Details, when set, is answered as the error's "details".
	Details any
}

func (e *apiError) Error() string { return e.Msg }

func notFound() error {
	return &apiError{Status: http.StatusNotFound, Code: "NOT_FOUND", Msg: "Not found."}
}

func invalid(msg string) error {
	return &apiError{Status: http.StatusUnprocessableEntity, Code: "INVALID_INPUT", Msg: msg}
}

func conflict(code, msg string) error {
	return &apiError{Status: http.StatusConflict, Code: code, Msg: msg}
}

func forbidden(code, msg string) error {
	return &apiError{Status: http.StatusForbidden, Code: code, Msg: msg}
}

// statusOf maps an error to the status and {"code", "message"} the module answers with.
// A core 403 or 404 is the module's 404: the viewer can't see that record.
func statusOf(err error) (int, map[string]string) {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.Status, map[string]string{"code": ae.Code, "message": ae.Msg}
	}
	var ce *coreError
	if errors.As(err, &ce) {
		switch ce.Status {
		case http.StatusTooManyRequests:
			return http.StatusTooManyRequests, map[string]string{"code": "RATE_LIMITED", "message": "Togavsu is busy. Try again in a moment."}
		case http.StatusNotFound, http.StatusForbidden:
			return http.StatusNotFound, map[string]string{"code": "NOT_FOUND", "message": "Not found."}
		case http.StatusUnprocessableEntity, http.StatusConflict, http.StatusRequestEntityTooLarge:
			msg := ce.Message
			if msg == "" {
				msg = "Togavsu refused the change."
			}
			return ce.Status, map[string]string{"code": strings.ToUpper(ce.Code), "message": msg}
		}
	}
	var oe *serverd.OpError
	if errors.As(err, &oe) {
		status := http.StatusUnprocessableEntity
		switch {
		case oe.Code == "PATH_OP_CANCELLED":
			status = http.StatusConflict
		case oe.Code == "TOOLCHAIN_MISSING" || oe.Code == "IO_ERROR":
			status = http.StatusServiceUnavailable
		case oe.Status != zero && oe.Status >= http.StatusInternalServerError:
			status = http.StatusBadGateway
		}
		return status, map[string]string{"code": oe.Code, "message": oe.Message}
	}
	if errors.Is(err, errNoViewer) {
		return http.StatusUnauthorized, map[string]string{"code": "UNAUTHENTICATED", "message": errNoViewer.Error()}
	}
	if errors.Is(err, errTooLarge) {
		return http.StatusRequestEntityTooLarge, map[string]string{"code": "INVALID_INPUT", "message": "The file is larger than the module opens (Largest single file setting)."}
	}
	if errors.Is(err, serverd.ErrUnavailable) {
		return http.StatusServiceUnavailable, map[string]string{"code": "TOOLCHAIN_MISSING", "message": "The PDF engine isn't answering right now. Try again in a moment."}
	}
	return http.StatusBadGateway, map[string]string{"code": "IO_ERROR", "message": "PDF can't finish that right now. Try again in a moment."}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// returnPath is the page a form post asked to go back to (a path inside the module).
func returnPath(r *http.Request) string {
	if !isForm(r) {
		return ""
	}
	if err := r.ParseForm(); err != nil {
		return ""
	}
	ret := r.PostFormValue("_return")
	if !strings.HasPrefix(ret, "/") || strings.HasPrefix(ret, "//") || strings.Contains(ret, "..") || strings.Contains(ret, "\\") {
		return ""
	}
	return ret
}

// fail answers an error: a page for a page request or a form post, JSON otherwise. The
// message names what was refused, never a value a person typed.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, body := statusOf(err)
	var ce *coreError
	if status == http.StatusTooManyRequests && errors.As(err, &ce) && ce.RetryAfter != "" {
		w.Header().Set("Retry-After", ce.RetryAfter)
	}
	if status >= http.StatusInternalServerError {
		s.logf("pdf: %s %s: %v", r.Method, r.URL.Path, err)
	}
	if returnPath(r) != "" || (r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/")) {
		s.render(w, status, "error", map[string]any{"Status": status, "Body": body})
		return
	}
	var ae *apiError
	if errors.As(err, &ae) && ae.Details != nil {
		writeJSON(w, status, map[string]any{"error": map[string]any{"code": ae.Code, "message": ae.Msg, "details": ae.Details}})
		return
	}
	writeJSON(w, status, map[string]any{"error": body})
}

// done answers a successful write: back to the page a form named (with {id} replaced by
// the new record's id), or JSON.
func (s *Server) done(w http.ResponseWriter, r *http.Request, status int, id string, v any) {
	if ret := returnPath(r); ret != "" {
		u, err := url.Parse(strings.ReplaceAll(ret, "{id}", url.PathEscape(id)))
		if err == nil {
			q := u.Query()
			q.Set("context", contextToken(r))
			u.RawQuery = q.Encode()
			http.Redirect(w, r, prefix+u.String(), http.StatusSeeOther)
			return
		}
	}
	writeJSON(w, status, v)
}

// readJSON decodes a JSON body (or, for a form post, the form fields named by fields
// into a map) into out.
func readJSON(r *http.Request, out any) error {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "application/x-www-form-urlencoded" {
		if err := r.ParseForm(); err != nil {
			return invalid("The form could not be read.")
		}
		m := map[string]any{}
		for k, vs := range r.PostForm {
			if k == "context" || k == "csrf" || k == "_return" || k == "_method" || len(vs) == zero {
				continue
			}
			m[k] = vs[len(vs)-one]
		}
		raw, _ := json.Marshal(m)
		if err := json.Unmarshal(raw, out); err != nil {
			return invalid("The form has a value of the wrong kind.")
		}
		return nil
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, int64(maxJSONBody)))
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return invalid("The request body is not valid JSON.")
	}
	return nil
}

// methodOverride lets a page form post stand for PUT or DELETE with a _method field, so
// the pages use the same endpoints an agent does.
func methodOverride(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && isForm(r) {
			if err := r.ParseForm(); err == nil {
				switch m := strings.ToUpper(r.PostFormValue("_method")); m {
				case http.MethodPut, http.MethodDelete:
					r.Method = m
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// opaqueCORS answers requests from the module frame, whose origin is opaque ("null"):
// the core's /m/ proxy answers the preflight and sets the CORS headers itself, and this
// adds the response headers the app reads (Content-Range on a byte range) so a module
// served straight still works.
func opaqueCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("Origin")), "null") {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", "null")
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Add("Access-Control-Expose-Headers", "Content-Range, Accept-Ranges, Content-Length, Content-Disposition")
			h.Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Headers", "Content-Type, Range, X-Upload-Offset, "+modkit.ContextHeader)
				h.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
