package acceptance

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
)

// fakeServerd stands in for raio-serverd and follows docs/contracts/serverd.md: the
// per-boot token on every call, every path inside the work root (anything else is
// INVALID_INPUT and nothing runs), NDJSON progress then one result or error line,
// cooperative cancel, the engine proxy and the templates list. Its PDF work is a copy
// of the input, so the suite needs no Rust, Java or qpdf.
type fakeServerd struct {
	t     *testing.T
	root  string
	token string
	srv   *httptest.Server

	mu       sync.Mutex
	gates    map[string]chan struct{} // op -> closed to let a blocked op finish
	started  map[string]chan string   // op -> job ids as they start
	cancels  map[string]chan struct{} // job id -> closed on /cancel
	running  int
	maxSeen  int
	configs  []map[string]int
	bodies   []string // every /ops and /tools body, to check what reached the engine
	engine   []map[string]string
	refusals int
}

func newFakeServerd(t *testing.T, root string) *fakeServerd {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	f := &fakeServerd{t: t, root: root, token: hex.EncodeToString(b), gates: map[string]chan struct{}{}, started: map[string]chan string{},
		cancels: map[string]chan struct{}{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// client is how the module reaches the fake.
func (f *fakeServerd) client() *serverd.Client {
	return &serverd.Client{Endpoint: func(context.Context) (string, string, error) {
		return f.srv.URL, f.token, nil
	}}
}

// block makes op wait until the returned func runs (or the job is cancelled), and
// returns a channel that gets each job id as the op starts.
func (f *fakeServerd) block(op string) (release func(), started <-chan string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := make(chan struct{})
	s := make(chan string, 16)
	f.gates[op], f.started[op] = g, s
	var once sync.Once
	return func() { once.Do(func() { close(g) }) }, s
}

func (f *fakeServerd) maxRunning() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxSeen
}

func (f *fakeServerd) allBodies() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.bodies, "\n")
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func (f *fakeServerd) inRoot(p string) bool {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		// An output folder that doesn't exist yet: check its parent.
		real, err = filepath.EvalSymlinks(filepath.Dir(p))
		if err != nil {
			return false
		}
	}
	base, _ := filepath.EvalSymlinks(f.root)
	rel, err := filepath.Rel(base, real)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// paths lists every absolute path in args.
func paths(x any, out *[]string) {
	switch t := x.(type) {
	case map[string]any:
		for _, v := range t {
			paths(v, out)
		}
	case []any:
		for _, v := range t {
			paths(v, out)
		}
	case string:
		if strings.HasPrefix(t, "/") {
			*out = append(*out, t)
		}
	}
}

func (f *fakeServerd) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(serverd.TokenHeader) != f.token {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", "token")
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/health":
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "engine": map[string]bool{"running": false},
			"tools": map[string]string{"java": "25.0.3", "qpdf": "12.2.0", "gs": "10.05.1", "ocrmypdf": "17.8.0", "tesseract": "5.5.0", "node": "24.18.0", "typst": "0.15.1"}})
	case r.Method == http.MethodPost && r.URL.Path == "/config":
		var c map[string]int
		_ = json.NewDecoder(r.Body).Decode(&c)
		f.mu.Lock()
		f.configs = append(f.configs, c)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	case r.Method == http.MethodGet && r.URL.Path == "/templates":
		_ = json.NewEncoder(w).Encode([]map[string]any{{"court": "eighth-circuit/missouri/state/supreme-court", "name": "Supreme Court of Missouri",
			"doctypes": []string{"opening-brief"}, "fields": []string{"case_number", "appellant", "respondent"}}})
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/cancel/"):
		id := strings.TrimPrefix(r.URL.Path, "/cancel/")
		f.mu.Lock()
		if c, ok := f.cancels[id]; ok {
			select {
			case <-c:
			default:
				close(c)
			}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	case strings.HasPrefix(r.URL.Path, "/engine/"):
		body, _ := io.ReadAll(r.Body)
		seen := map[string]string{"rest": strings.TrimPrefix(r.URL.Path, "/engine/"), "method": r.Method, "query": r.URL.RawQuery,
			"context_header": r.Header.Get("X-Togavsu-Context-Token"), "cookie": r.Header.Get("Cookie"), "authorization": r.Header.Get("Authorization"),
			"body": string(body)}
		f.mu.Lock()
		f.engine = append(f.engine, seen)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(seen)
	case r.Method == http.MethodPost && (strings.HasPrefix(r.URL.Path, "/ops/") || strings.HasPrefix(r.URL.Path, "/tools/")):
		f.op(w, r)
	default:
		writeErr(w, http.StatusNotFound, "INVALID_INPUT", "unknown endpoint")
	}
}

var pageMark = regexp.MustCompile(`/Type /Page\b`)

func (f *fakeServerd) op(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		JobID string         `json:"job_id"`
		Args  map[string]any `json:"args"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.JobID == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_INPUT", "body")
		return
	}
	var ps []string
	paths(body.Args, &ps)
	for _, p := range ps {
		if !f.inRoot(p) {
			f.mu.Lock()
			f.refusals++
			f.mu.Unlock()
			writeErr(w, http.StatusBadRequest, "INVALID_INPUT", "a path outside the work root")
			return
		}
	}
	op := filepath.Base(r.URL.Path)
	f.mu.Lock()
	f.bodies = append(f.bodies, string(raw))
	cancel := make(chan struct{})
	f.cancels[body.JobID] = cancel
	gate, started := f.gates[op], f.started[op]
	f.running++
	if f.running > f.maxSeen {
		f.maxSeen = f.running
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.running--
		f.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	flush := func() {
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
	}
	result := func(v any) { _ = enc.Encode(map[string]any{"result": v}) }
	fail := func(code, msg string) {
		_ = enc.Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
	}
	a := body.Args
	out, _ := a["output_dir"].(string)
	str := func(k string) string { s, _ := a[k].(string); return s }
	switch op {
	case "status":
		result(map[string]any{"ops": []map[string]any{{"name": "ocr", "available": true, "missingTools": []string{}, "filingStep": "make-searchable", "maxInputBytes": nil}},
			"toolchain": map[string]bool{"qpdf": true, "ghostscript": true, "ocrmypdf": true, "node": true}, "filingSteps": map[string]any{"make-searchable": "ocr"}})
		return
	case "page_count", "document_facts":
		b, err := os.ReadFile(str("grant"))
		if err != nil {
			fail("IO_ERROR", "read")
			return
		}
		n := len(pageMark.FindAll(b, -1))
		if op == "page_count" {
			result(map[string]int{"pageCount": n})
		} else {
			result(map[string]any{"pageCount": n, "sizeBytes": len(b), "encrypted": false})
		}
		return
	case "diagnostics_scrub_text":
		text := regexp.MustCompile(`(/[A-Za-z0-9._-]+)+|[A-Za-z0-9._-]+@[A-Za-z0-9.-]+`).ReplaceAllString(str("text"), "[redacted]")
		result(map[string]string{"text": text})
		return
	case "render_template":
		if str("court") == "no-such-court" {
			fail("OP_FAILED", "error: file not found (searched at courts/no-such-court/template.typ)")
			return
		}
		p := filepath.Join(out, "caption.pdf")
		_ = os.WriteFile(p, synthPDF(1, "Caption "+str("doctype")), 0o600)
		result(map[string]string{"path": p})
		return
	case "read_production_continuation":
		b, err := os.ReadFile(filepath.Join(str("directoryGrant"), "raio-manifest", "manifest.json"))
		if err != nil {
			fail("OP_FAILED", "This folder doesn't look like a RaioPDF production package.")
			return
		}
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		result(map[string]any{"prefix": m["prefix"], "digits": 4, "nextNumber": m["nextNumber"], "lastBates": "x", "createdAt": "2026-12-18T00:00:00Z", "fileCount": 1})
		return
	}
	// Long ops: two progress lines, an optional gate, then the work.
	_ = enc.Encode(map[string]any{"progress": map[string]any{"op": op, "page": 1, "total": 2}})
	flush()
	if started != nil {
		started <- body.JobID
	}
	if gate != nil {
		select {
		case <-gate:
		case <-cancel:
			fail("PATH_OP_CANCELLED", "Operation cancelled.")
			return
		case <-r.Context().Done():
			return
		}
	}
	select {
	case <-cancel:
		fail("PATH_OP_CANCELLED", "Operation cancelled.")
		return
	default:
	}
	_ = enc.Encode(map[string]any{"progress": map[string]any{"op": op, "page": 2, "total": 2}})
	flush()
	if out == "" {
		fail("INVALID_INPUT", "no output_dir")
		return
	}
	switch op {
	case "build_production_set":
		// A continuation names the prior package's folder, which must hold its manifest.
		var continuation any
		if cf, ok := a["continueFrom"]; ok && cf != nil {
			dir, _ := cf.(string)
			b, err := os.ReadFile(filepath.Join(dir, "raio-manifest", "manifest.json"))
			if dir == "" || err != nil {
				fail("INVALID_INPUT", "continueFrom is not a production package folder")
				return
			}
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			continuation = map[string]any{"mode": "strict", "priorLastBates": fmt.Sprintf("%s%04d", m["prefix"], int(m["nextNumber"].(float64))-1)}
		}
		pkg := filepath.Join(out, "PROD001")
		vol := filepath.Join(pkg, "VOL001")
		_ = os.MkdirAll(vol, 0o700)
		_ = os.MkdirAll(filepath.Join(pkg, "raio-manifest"), 0o700)
		srcs, _ := a["sources"].([]any)
		for i, s := range srcs {
			m, _ := s.(map[string]any)
			b, err := os.ReadFile(m["grant"].(string))
			if err != nil {
				fail("IO_ERROR", "read")
				return
			}
			_ = os.WriteFile(filepath.Join(vol, fmt.Sprintf("%s%04d.pdf", str("prefix"), i+1)), b, 0o600)
		}
		_ = os.WriteFile(filepath.Join(pkg, "index.csv"), []byte("begin,end\n"), 0o600)
		_ = os.WriteFile(filepath.Join(pkg, "loadfile.dat"), []byte("þBEGBATESþ\n"), 0o600)
		_ = os.WriteFile(filepath.Join(pkg, "privilege-log.csv"), []byte("entry\n"), 0o600)
		_ = os.WriteFile(filepath.Join(pkg, "raio-manifest", "manifest.json"), []byte(fmt.Sprintf(`{"prefix":%q,"nextNumber":%d}`, str("prefix"), len(srcs)+1)), 0o600)
		result(map[string]any{"packageRoot": pkg, "indexLocation": filepath.Join(pkg, "index.csv"), "nextNumber": len(srcs) + 1,
			"fileCount": len(srcs), "loadFileDat": filepath.Join(pkg, "loadfile.dat"), "privilegeLogLocation": filepath.Join(pkg, "privilege-log.csv"),
			"duplicateCount": 0, "withheldCount": 0, "redactedCount": 0, "slipSheetCount": 0, "continuation": continuation})
		return
	}
	if op == "split_by_max_bytes" {
		b, err := os.ReadFile(str("grant"))
		if err != nil {
			fail("INVALID_INPUT", "no input")
			return
		}
		var parts []map[string]any
		for i := 1; i <= 2; i++ {
			name := fmt.Sprintf("part-%d.pdf", i)
			p := filepath.Join(out, name)
			_ = os.WriteFile(p, synthPDF(1, name), 0o600)
			parts = append(parts, map[string]any{"path": p, "name": name, "pageIndexes": []int{i - 1}, "byteLength": len(b) / 2, "oversized": false})
		}
		if str("failPart") != "" {
			// A part the engine names but never wrote.
			parts = append(parts, map[string]any{"path": filepath.Join(out, "missing.pdf"), "name": "missing.pdf", "pageIndexes": []int{2}, "byteLength": 1, "oversized": false})
		}
		result(map[string]any{"parts": parts, "opReport": map[string]any{"op": op, "tool": "fake", "durationMs": 1, "notes": []string{}}})
		return
	}
	in := str("grant")
	if in == "" {
		if list, ok := a["inputGrants"].([]any); ok && len(list) > 0 {
			in, _ = list[0].(string)
		}
	}
	b, err := os.ReadFile(in)
	if err != nil {
		fail("INVALID_INPUT", "no input")
		return
	}
	name := op + "-out.pdf"
	p := filepath.Join(out, name)
	_ = os.WriteFile(p, b, 0o600)
	res := map[string]any{"path": p, "name": name, "sizeBytes": len(b), "pageCount": len(pageMark.FindAll(b, -1)),
		"opReport": map[string]any{"op": op, "tool": "fake", "durationMs": 1, "inputSizeBytes": len(b), "outputSizeBytes": len(b), "notes": []string{}}}
	if op == "protect" {
		res["verification"] = map[string]any{"encryption": "AES-256", "pageCount": 1}
	}
	result(res)
}

// synthPDF is a small synthetic PDF with pages and text (no real document).
func synthPDF(pages int, text string) []byte {
	var b strings.Builder
	b.WriteString("%PDF-1.7\n%synthetic test document\n1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n")
	b.WriteString("2 0 obj << /Type /Pages /Count " + fmt.Sprint(pages) + " >> endobj\n")
	for i := range pages {
		fmt.Fprintf(&b, "%d 0 obj << /Type /Page /Parent 2 0 R >> endobj\n%% page %d: %s\n", i+3, i+1, text)
	}
	b.WriteString("trailer << /Root 1 0 R >>\n%%EOF\n")
	return []byte(b.String())
}
