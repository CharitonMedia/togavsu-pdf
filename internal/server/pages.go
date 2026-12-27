package server

import (
	"bytes"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// Module pages, drawn on the server like the other modules' pages. Their forms post to
// the same /api/ endpoints an agent calls, with the frame's session CSRF token.

var pages = template.Must(template.New("pages").Funcs(template.FuncMap{
	"link": func(ctx, p string, kv ...string) string {
		q := url.Values{"context": {ctx}}
		for i := zero; i+one < len(kv); i += two {
			if kv[i+one] != "" {
				q.Set(kv[i], kv[i+one])
			}
		}
		return prefix + p + "?" + q.Encode()
	},
	"prefix": func() string { return prefix },
	"api":    func(p string) string { return prefix + "/api" + p },
	"size":   sizeLabel,
}).ParseFS(pdf.Pages(), "*.html"))

// sizeLabel is a short, human byte size for a page: decimal bytes, kilobytes and
// megabytes, one decimal for KB and MB. Under a kilobyte it is whole bytes, so a
// small PDF reads "812 B" instead of "0.0 MB". A kilobyte count that would round up
// to a full megabyte (1000.0 KB) is shown as megabytes, so no size reads "1000.0 KB".
func sizeLabel(n int64) string {
	switch {
	case n < int64(sizeKB):
		return strconv.FormatInt(n, decimal) + " B"
	case n < int64(sizeRoll):
		return strconv.FormatFloat(float64(n)/float64(sizeKB), 'f', one, floatBits) + " KB"
	default:
		return strconv.FormatFloat(float64(n)/float64(sizeMB), 'f', one, floatBits) + " MB"
	}
}

func (s *Server) render(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, name, data); err != nil {
		s.logf("pdf: page %s: %v", name, err)
		http.Error(w, "the page could not be drawn", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// pageData is what every page template gets.
type pageData struct {
	Title   string
	Context string
	CSRF    string
	Viewer  viewer
	Matter  *coreMatter
	Data    any
}

func (s *Server) page(w http.ResponseWriter, r *http.Request, v viewer, name, title string, m *coreMatter, data any) {
	s.render(w, http.StatusOK, name, pageData{Title: title, Context: v.Token, CSRF: r.Header.Get(modulekit.FrameSessionCSRFHeader),
		Viewer: v, Matter: m, Data: data})
}

type homeData struct {
	Docs    []docView
	Query   string
	Matters []coreMatter
	Files   []fileEntry
	Picked  *coreMatter
}

// homePage: recent documents, Open a matter file, and the full app.
func (s *Server) homePage(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	docs, err := s.recentDocs(ctx, v, recentDocs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data := homeData{Docs: docs, Query: strings.TrimSpace(r.URL.Query().Get("query"))}
	q := url.Values{}
	if data.Query != "" {
		q.Set("q", data.Query)
	}
	if data.Matters, err = listAll[coreMatter](ctx, s, "/api/v1/matters", q, v.Token, recentDocs); err != nil {
		s.fail(w, r, err)
		return
	}
	if id := r.URL.Query().Get("matter_id"); id != "" {
		m, err := s.getMatter(ctx, v.Token, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		data.Picked = &m
		if data.Files, err = s.matterFiles(ctx, v, id, true); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.page(w, r, v, "home", "PDF", nil, data)
}

type matterData struct {
	Files []fileEntry
	Jobs  []jobView
}

// matterPage: the matter's PDFs with Open, the builders started from this matter, and
// their recent jobs. It serves the matter tab and the Open PDF tools action.
func (s *Server) matterPage(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	id := v.MatterID
	if q := r.URL.Query().Get("matter_id"); q != "" {
		id = q
	}
	if id == "" {
		s.fail(w, r, notFound())
		return
	}
	m, err := s.getMatter(ctx, v.Token, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	files, err := s.matterFiles(ctx, v, id, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	jobs, err := s.recentJobList(ctx, v, id, recentJobs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.page(w, r, v, "matter", "PDF", &m, matterData{Files: files, Jobs: jobs})
}

func (s *Server) adminSettingsPage(w http.ResponseWriter, r *http.Request, v viewer) {
	views, err := s.settingViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.page(w, r, v, "admin-settings", "PDF settings", nil, views)
}

func (s *Server) adminPacksPage(w http.ResponseWriter, r *http.Request, v viewer) {
	list, err := s.packList(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.page(w, r, v, "admin-packs", "Court packs", nil, list)
}

// packLeaf is one value in a pack, by its JSON pointer.
type packLeaf struct {
	Pointer string
	Value   string
	Firm    *firmValue
}

type packPageData struct {
	ID     string
	Name   string
	Source string
	Leaves []packLeaf
	Firm   []firmValue
}

func (s *Server) adminPackPage(w http.ResponseWriter, r *http.Request, v viewer) {
	pv, err := s.packFor(r.Context(), v.Token, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var doc any
	if err := json.Unmarshal(pv.Pack, &doc); err != nil {
		s.fail(w, r, err)
		return
	}
	firm := map[string]*firmValue{}
	for i := range pv.FirmValues {
		firm[pv.FirmValues[i].Pointer] = &pv.FirmValues[i]
	}
	var leaves []packLeaf
	var walk func(p string, x any)
	walk = func(p string, x any) {
		switch t := x.(type) {
		case map[string]any:
			keys := make([]string, zero, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(p+"/"+strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1"), t[k])
			}
		case []any:
			for i, it := range t {
				walk(p+"/"+strconv.Itoa(i), it)
			}
		default:
			raw, _ := json.Marshal(t)
			leaves = append(leaves, packLeaf{Pointer: p, Value: string(raw), Firm: firm[p]})
		}
	}
	walk("", doc)
	name := ""
	if m, ok := doc.(map[string]any); ok {
		name = asString(m["name"])
	}
	s.page(w, r, v, "admin-pack", "Court pack: "+name, nil, packPageData{ID: pv.ID, Name: name, Source: pv.Source, Leaves: leaves, Firm: pv.FirmValues})
}

type firmDefaultsData struct {
	Firm []firmPrefView
	Keys []string
	Mine map[string]bool
}

func (s *Server) adminFirmDefaultsPage(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	list, err := s.firmPrefList(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	mine := map[string]bool{}
	rows, err := s.c.DB.QueryContext(ctx, `SELECT key FROM prefs WHERE user_id = $1`, v.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err == nil {
			mine[k] = true
		}
	}
	rows.Close()
	keys := make([]string, zero, len(firmKeys))
	for k := range firmKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	s.page(w, r, v, "admin-firm-defaults", "Firm defaults", nil, firmDefaultsData{Firm: list, Keys: keys, Mine: mine})
}

func (s *Server) adminDiagnosticsPage(w http.ResponseWriter, r *http.Request, v viewer) {
	d, err := s.diagnosticsFor(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.page(w, r, v, "admin-diagnostics", "PDF diagnostics", nil, d)
}
