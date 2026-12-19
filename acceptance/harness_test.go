// Package acceptance is the PDF module's acceptance suite on the real composed core
// (pkg/modulekit/coretest). The module is installed from its signed package, approved
// on the admin's Modules tab, and served in this process from the deployment's own
// token, webhook secret and database login, with raio-serverd replaced by a stand-in
// that follows docs/contracts/serverd.md. Synthetic data only.
package acceptance

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu-pdf/internal/server"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

type kit struct {
	*coretest.Core
	t      *testing.T
	fake   *fakeServerd
	work   string
	packs  string
	ui     string
	logs   *syncBuffer
	signed []byte

	mu        sync.Mutex
	srv       *server.Server
	offset    time.Duration
	frameCSRF sync.Map
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// now is the module's clock: real time plus what the test moved it on.
func (k *kit) now() time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	return time.Now().Add(k.offset)
}

func (k *kit) advance(d time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.offset += d
}

func (k *kit) server() *server.Server {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.srv
}

// newKit starts the core, serves the module with a stand-in raio-serverd, and builds its
// signed package with a throwaway key, without installing it.
func newKit(t *testing.T) *kit {
	t.Helper()
	c := coretest.New(t)
	k := &kit{Core: c, t: t, logs: &syncBuffer{}, work: t.TempDir(), packs: t.TempDir(), ui: t.TempDir()}
	k.fake = newFakeServerd(t, k.work)
	writePacks(t, k.packs)
	if err := os.WriteFile(filepath.Join(k.ui, "index.html"), []byte("<!doctype html><title>RaioPDF</title><div id=root></div>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(k.ui, "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(k.ui, "assets", "app.js"), []byte("console.log('raiopdf')"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s := k.server(); s != nil {
			s.Close()
		}
		if t.Failed() {
			t.Logf("module log:\n%s", k.logs.String())
		}
	})
	c.Serve(pdf.ID, func(m coretest.Module) http.Handler {
		s, err := server.New(server.Config{Core: m.CoreURL, Token: m.Token, WebhookSecret: m.WebhookSecret, DB: m.DB, Serverd: k.fake.client(),
			WorkRoot: k.work, PacksDir: k.packs, UIDir: k.ui, Now: k.now, Log: log.New(k.logs, "", 0), NoBackground: true})
		if err != nil {
			t.Fatal(err)
		}
		k.mu.Lock()
		old := k.srv
		k.srv = s
		k.mu.Unlock()
		if old != nil {
			old.Close()
		}
		h := s.Handler()
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.Header.Get(modulekit.FrameSessionCSRFHeader) != "" {
				k.frameCSRF.Store(r.URL.Query().Get("context"), r.Header.Get(modulekit.FrameSessionCSRFHeader))
			}
			h.ServeHTTP(w, r)
		})
	})
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	files, err := pdf.Files()
	if err != nil {
		t.Fatal(err)
	}
	k.signed, _, err = modulekit.BuildInstallable(priv, files)
	if err != nil {
		t.Fatal(err)
	}
	c.TrustKey("PDF test key", pub)
	return k
}

// installed is newKit with the module installed and every permission approved.
func installed(t *testing.T) *kit {
	t.Helper()
	k := newKit(t)
	k.Install(k.signed)
	k.ApproveAll(pdf.ID)
	return k
}

// writePacks writes two synthetic bundled packs and their manifest, the way
// raio/packages/rules/data lays them out.
func writePacks(t *testing.T, dir string) {
	t.Helper()
	packs := map[string]string{
		"testcounty-efiling": `{"id":"testcounty-efiling","schemaVersion":2,"name":"Testcounty eFiling","packVersion":"1.0.0","maxFileBytes":10485760,"recommendedMaxFileBytes":5242880,"pageSize":"letter","orientation":"portrait","filenameMaxChars":80,"ocr":{"stance":"required","note":"Synthetic note"},"constraints":[{"id":"file-size","label":"Portal file size cap","kind":"portal","authority":"Synthetic Rule 1.1","lastVerified":"2026-12-18","applicability":{"scope":"statewide"}},{"id":"searchable-text","label":"Searchable text","kind":"rule","authority":"Synthetic Rule 2.1","lastVerified":"2026-12-18","applicability":{"scope":"statewide"}}]}`,
		"federal-test":       `{"id":"federal-test","schemaVersion":2,"name":"Federal test court","packVersion":"1.0.0","maxFileBytes":52428800,"pageSize":"letter","orientation":"portrait","constraints":[]}`,
	}
	manifest := map[string]any{}
	for id, body := range packs {
		if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(body))
		manifest[id] = map[string]string{"file": id + ".json", "sha256": hex.EncodeToString(sum[:])}
	}
	raw, _ := json.Marshal(map[string]any{"version": 1, "packs": manifest})
	if err := os.WriteFile(filepath.Join(dir, "packs.manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// ctx is a context token for who on the module (matter for a matter screen), or "" when
// the core issues none.
func (k *kit) ctx(who, matter string) string {
	k.t.Helper()
	body := map[string]any{}
	if matter != "" {
		body["matter_id"] = matter
	}
	r := k.As(who).Do("POST", "/api/v1/modules/"+pdf.ID+"/context-tokens", body)
	if r.Code != http.StatusCreated {
		return ""
	}
	tok, _ := r.JSON["token"].(string)
	return tok
}

// resp is one answer from the module.
type resp struct {
	Code   int
	Header http.Header
	Body   []byte
}

func (r resp) json(t *testing.T, out any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, out); err != nil {
		t.Fatalf("not JSON (%d): %s", r.Code, r.Body)
	}
}

func (r resp) obj(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	r.json(t, &m)
	return m
}

// call sends one request to the module through the core's /m/pdf/ route the way an agent
// or the app in its opaque-origin frame does: the context token in its header, no
// session cookie. body is nil, []byte (raw) or anything JSON.
func (k *kit) call(tok, method, path string, body any, hdr ...string) resp {
	k.t.Helper()
	var rd io.Reader
	ctype := ""
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
		ctype = "application/pdf"
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			k.t.Fatal(err)
		}
		rd, ctype = bytes.NewReader(raw), "application/json"
	}
	req, err := http.NewRequest(method, k.URL+"/m/"+pdf.ID+path, rd)
	if err != nil {
		k.t.Fatal(err)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if tok != "" {
		req.Header.Set(coretest.ContextHeader, tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		k.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{Code: res.StatusCode, Header: res.Header, Body: b}
}

// as is call with a fresh context token for who.
func (k *kit) as(who, method, path string, body any, hdr ...string) resp {
	k.t.Helper()
	return k.call(k.ctx(who, ""), method, path, body, hdr...)
}

func (k *kit) want(r resp, code int) resp {
	k.t.Helper()
	if r.Code != code {
		k.t.Fatalf("status %d, want %d: %s", r.Code, code, r.Body)
	}
	return r
}

// page opens a module page as who through the core with the viewer's session (the frame
// way), so the module sees the frame session CSRF token.
func (k *kit) page(who, tok, path string) coretest.Resp {
	k.t.Helper()
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return k.As(who).Do("GET", "/m/"+pdf.ID+path+sep+"context="+url.QueryEscape(tok), nil)
}

// form posts a page form as who with the frame session CSRF a GET handed out.
func (k *kit) form(who, tok, path string, fields url.Values) coretest.Resp {
	k.t.Helper()
	k.page(who, tok, "/home")
	csrf, ok := k.frameCSRF.LoadAndDelete(tok)
	if !ok {
		k.t.Fatal("an authenticated module GET carried no frame session CSRF")
	}
	fields.Set("context", tok)
	fields.Set("csrf", csrf.(string))
	return k.As(who).Do("POST", "/m/"+pdf.ID+path, fields, "X-CSRF-Token", csrf.(string))
}

// seedPDF publishes a synthetic PDF on matter as who through the core API (a person's own
// upload) and returns its file id.
func (k *kit) seedPDF(who, matter, name string, data []byte, attorneyOnly bool) string {
	k.t.Helper()
	u := k.As(who)
	sum := sha256.Sum256(data)
	up := u.Do("POST", "/api/v1/file-uploads", map[string]any{"file_name": name, "size_bytes": len(data), "sha256": hex.EncodeToString(sum[:]),
		"media_type": "application/pdf", "matter_id": matter})
	if up.Code != http.StatusCreated {
		k.t.Fatalf("upload: %d %s", up.Code, up.Body)
	}
	id := up.JSON["id"].(string)
	chunk := int(up.JSON["chunk_size_bytes"].(float64))
	for off := 0; off < len(data); off += chunk {
		end := min(off+chunk, len(data))
		r := u.Raw("PUT", "/api/v1/file-uploads/"+id, data[off:end], "Content-Type", "application/octet-stream",
			"Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, end-1, len(data)))
		if r.Code != http.StatusOK {
			k.t.Fatalf("chunk: %d %s", r.Code, r.Body)
		}
	}
	if r := u.Do("POST", "/api/v1/file-uploads/"+id+"/complete", map[string]any{}); r.Code != http.StatusOK {
		k.t.Fatalf("complete: %d %s", r.Code, r.Body)
	}
	pub := u.Do("POST", "/api/v1/files", map[string]any{"upload_id": id, "name": name, "matter_id": matter, "attorney_only": attorneyOnly})
	if pub.Code != http.StatusCreated {
		k.t.Fatalf("publish: %d %s", pub.Code, pub.Body)
	}
	return pub.JSON["id"].(string)
}

// versionsOf lists a file's versions as the admin, oldest first.
func (k *kit) versionsOf(fileID string) []map[string]any {
	k.t.Helper()
	r := k.Admin.Must(http.StatusOK, "GET", "/api/v1/files/"+fileID+"/versions", nil)
	var out []map[string]any
	for _, v := range r.JSON["data"].([]any) {
		out = append(out, v.(map[string]any))
	}
	return out
}

// download reads a file version's bytes as the admin.
func (k *kit) download(fileID, versionID string) []byte {
	k.t.Helper()
	r := k.Admin.Do("GET", "/api/v1/files/"+fileID+"/versions/"+versionID+"/download", nil)
	if r.Code != http.StatusOK {
		k.t.Fatalf("download: %d %s", r.Code, r.Body)
	}
	return []byte(r.Body)
}

// fileOf reads a core file as the admin.
func (k *kit) fileOf(id string) map[string]any {
	k.t.Helper()
	return k.Admin.Must(http.StatusOK, "GET", "/api/v1/files/"+id, nil).JSON
}

// open makes a workspace document of a file for the viewer behind tok.
func (k *kit) open(tok, fileID string) map[string]any {
	k.t.Helper()
	return k.want(k.call(tok, "POST", "/api/documents", map[string]any{"file_id": fileID}), http.StatusCreated).obj(k.t)
}

// setSetting saves module settings as the admin through the module's settings endpoint.
func (k *kit) setSetting(values map[string]any) {
	k.t.Helper()
	k.want(k.as(coretest.Admin, "PUT", "/api/settings", values), http.StatusOK)
}

// workFiles lists every regular file left in the work folder.
func (k *kit) workFiles() []string {
	k.t.Helper()
	var out []string
	_ = filepath.Walk(k.work, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// ndjson splits an NDJSON body into objects.
func ndjson(t *testing.T, b []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("not NDJSON: %s", b)
		}
		out = append(out, m)
	}
	return out
}
