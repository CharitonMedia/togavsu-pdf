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
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
)

// testServer is a Server on a scratch schema of the test Postgres
// (TOGAVSU_TEST_DATABASE_URL, a superuser URL, as for the acceptance suite) and a
// temporary work folder, with a stand-in core (fakeCore) and no timers. It skips
// when no database is set, as coretest does.
func testServer(t *testing.T) *Server {
	t.Helper()
	raw := os.Getenv("TOGAVSU_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("TOGAVSU_TEST_DATABASE_URL is not set")
	}
	admin, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	schema := "pdf_unit_" + hex.EncodeToString(b)
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	migrations, err := filepath.Glob(filepath.Join("..", "..", "package", "migrations", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, migration := range migrations {
		ddl, err := os.ReadFile(migration)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(ddl)); err != nil {
			t.Fatal(err)
		}
	}
	s, err := New(Config{DB: db, WorkRoot: t.TempDir(), NoBackground: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	// A core that answers the settings read (no firm values) and the file calls.
	core := httptest.NewServer(&fakeCore{})
	t.Cleanup(core.Close)
	s.c.Core = core.URL
	return s
}

func writePDF(t *testing.T, s *Server, text string) string {
	t.Helper()
	p := s.tmpFile()
	if err := os.WriteFile(p, []byte(pdfMagic+" "+text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A document that is being made while the retention sweep runs keeps its working copy:
// the sweep's orphan pass waits until the document's row exists.
func TestNewDocSurvivesASweepThatRunsWhileItIsMade(t *testing.T) {
	s := testServer(t)
	ctx := t.Context()
	swept := make(chan struct{})
	var sweepErr error
	s.docPlaced = func(string) {
		go func() {
			sweepErr = s.Sweep(context.Background())
			close(swept)
		}()
		// Give the sweep the window between the folder and the row. It waits for the
		// row, so this only ends early if the sweep doesn't wait.
		select {
		case <-swept:
		case <-time.After(time.Second):
		}
	}
	d, err := s.newDoc(ctx, docRow{UserID: "user-1", Name: "sample.pdf", Origin: "upload"}, writePDF(t, s, "live"))
	if err != nil {
		t.Fatal(err)
	}
	<-swept
	if sweepErr != nil {
		t.Fatal(sweepErr)
	}
	if _, err := os.Stat(s.docPath(d.ID)); err != nil {
		t.Fatalf("the new document's working copy was swept: %v", err)
	}

	// A folder no document records is still removed.
	s.docPlaced = nil
	orphan := s.docDir("orphan-folder")
	if err := os.MkdirAll(orphan, dirMode); err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an orphan folder was kept: %v", err)
	}
	if _, err := os.Stat(s.docPath(d.ID)); err != nil {
		t.Fatalf("a recorded document was swept: %v", err)
	}
}

// GET /jobs/{id} while a job finishes: the job's record is still being written (here,
// held by a row lock), but its status, result, error and finish time agree.
func TestLoadJobAnswersAFinishedJobsResultBeforeItsRecordIsWritten(t *testing.T) {
	s := testServer(t)
	ctx := t.Context()
	v := viewer{UserID: "user-1"}
	cases := []struct {
		name   string
		res    any
		err    error
		status string
	}{
		{"succeeded", map[string]any{"outputGrant": "doc-1"}, nil, jobSucceeded},
		{"failed", nil, &serverd.OpError{Code: "INVALID_INPUT", Message: "No such page."}, jobFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			j, err := s.enqueue(ctx, v, "", "op", "page_count", "", "", nil, func(context.Context, *job) (any, error) {
				close(started)
				<-release
				return c.res, c.err
			})
			if err != nil {
				t.Fatal(err)
			}
			<-started
			tx, err := s.c.DB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(`SELECT 1 FROM jobs WHERE id = $1 FOR UPDATE`, j.ID); err != nil {
				t.Fatal(err)
			}
			close(release)
			<-j.finished // terminal in memory; finish now waits on the row lock

			jv, err := s.loadJob(ctx, v, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			if jv.Status != c.status || jv.FinishedAt == nil {
				t.Fatalf("status %q finished_at %v", jv.Status, jv.FinishedAt)
			}
			if c.err == nil {
				want, _ := json.Marshal(c.res)
				if string(jv.Result) != string(want) || jv.Error != nil {
					t.Fatalf("result %s error %s", jv.Result, jv.Error)
				}
			} else {
				var oe serverd.OpError
				if jv.Result != nil || json.Unmarshal(jv.Error, &oe) != nil || oe.Code != "INVALID_INPUT" {
					t.Fatalf("result %s error %s", jv.Result, jv.Error)
				}
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}

			// Once the record is written (finish ends the job's context last), it says
			// the same.
			<-j.ctx.Done()
			s.jobs.mu.Lock()
			delete(s.jobs.byID, j.ID)
			s.jobs.mu.Unlock()
			stored, err := s.loadJob(ctx, v, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Status != jv.Status || !sameJSON(stored.Result, jv.Result) || !sameJSON(stored.Error, jv.Error) || *stored.FinishedAt != *jv.FinishedAt {
				t.Fatalf("record %+v, memory %+v", stored, jv)
			}
		})
	}
}

// sameJSON compares two JSON values (Postgres jsonb reformats what it stores).
func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return string(xa) == string(ya)
}

// Two requests with the same chunk offset, such as a retry that overlaps the original:
// the second waits for the first and is then refused, so no byte lands twice.
func TestOverlappingChunksForOneUploadAppendOnce(t *testing.T) {
	s := testServer(t)
	v := viewer{UserID: "user-1"}
	start := httptest.NewRecorder()
	s.startUpload(start, httptest.NewRequest(http.MethodPost, "/api/uploads", bytes.NewReader([]byte(`{"name":"sample.pdf","size":8}`))), v)
	if start.Code != http.StatusCreated {
		t.Fatalf("start: %d %s", start.Code, start.Body)
	}
	var up struct {
		ID string `json:"upload_id"`
	}
	if err := json.Unmarshal(start.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}
	chunk := func(body io.Reader) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, "/api/uploads/"+up.ID+"?offset=0", body)
		r.SetPathValue("upload_id", up.ID)
		w := httptest.NewRecorder()
		s.putUploadChunk(w, r, v)
		return w
	}

	// The first request is mid-body (its first bytes read) when the second arrives.
	pr, pw := io.Pipe()
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- chunk(pr) }()
	if _, err := pw.Write([]byte("%P")); err != nil {
		t.Fatal(err)
	}
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- chunk(bytes.NewReader([]byte("%PDF"))) }()
	var retry *httptest.ResponseRecorder
	select {
	case retry = <-second:
	case <-time.After(500 * time.Millisecond):
	}
	if _, err := pw.Write([]byte("DF")); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	if w := <-first; w.Code != http.StatusOK {
		t.Fatalf("first chunk: %d %s", w.Code, w.Body)
	}
	if retry == nil {
		retry = <-second
	}
	if retry.Code != http.StatusConflict {
		t.Fatalf("overlapping chunk: %d %s", retry.Code, retry.Body)
	}
	got, err := os.ReadFile(s.partPath(up.ID))
	if err != nil {
		t.Fatal(err)
	}
	var received int64
	if err := s.c.DB.QueryRow(`SELECT received_bytes FROM uploads WHERE id = $1`, up.ID).Scan(&received); err != nil {
		t.Fatal(err)
	}
	if string(got) != "%PDF" || received != 4 {
		t.Fatalf("upload holds %q with %d bytes recorded, want %q and 4", got, received, "%PDF")
	}

	// The next chunk, at the right offset, goes on.
	r := httptest.NewRequest(http.MethodPut, "/api/uploads/"+up.ID+"?offset=4", bytes.NewReader([]byte("-1.7")))
	r.SetPathValue("upload_id", up.ID)
	w := httptest.NewRecorder()
	s.putUploadChunk(w, r, v)
	if w.Code != http.StatusOK {
		t.Fatalf("next chunk: %d %s", w.Code, w.Body)
	}
	if s.uploads.m[up.ID] != nil {
		t.Fatal("the upload's lock outlived its requests")
	}
}

// A document a request uses after the sweep chose it as expired, before the sweep
// removed it, stays; one nobody used is removed, and a request for it then finds none.
func TestSweepKeepsADocumentUsedAfterItWasChosen(t *testing.T) {
	s := testServer(t)
	ctx := t.Context()
	used, err := s.newDoc(ctx, docRow{UserID: "user-1", Name: "used.pdf", Origin: "upload"}, writePDF(t, s, "used"))
	if err != nil {
		t.Fatal(err)
	}
	idle, err := s.newDoc(ctx, docRow{UserID: "user-1", Name: "idle.pdf", Origin: "upload"}, writePDF(t, s, "idle"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.c.DB.Exec(`UPDATE workspace_documents SET last_used_at = $1`, s.now().Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	s.docsExpiring = func(ids []string) {
		if len(ids) != 2 {
			t.Errorf("expired documents chosen: %v", ids)
		}
		if err := s.touch(ctx, used.ID); err != nil {
			t.Errorf("touch: %v", err)
		}
	}
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.docPath(used.ID)); err != nil {
		t.Fatalf("a document used after the sweep chose it was removed: %v", err)
	}
	if n := countRows(t, s, used.ID); n != 1 {
		t.Fatalf("the used document's row: %d", n)
	}
	if _, err := os.Stat(s.docDir(idle.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an unused expired document was kept: %v", err)
	}
	if n := countRows(t, s, idle.ID); n != 0 {
		t.Fatalf("the unused document's row: %d", n)
	}
	if err := s.touch(ctx, idle.ID); err == nil {
		t.Fatal("using a removed document succeeded")
	}
}

func countRows(t *testing.T, s *Server, id string) int {
	t.Helper()
	var n int
	if err := s.c.DB.QueryRow(`SELECT count(*) FROM workspace_documents WHERE id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// eofHook is a request body that runs a func once it has been read to the end.
type eofHook struct {
	r    io.Reader
	once sync.Once
	at   func()
}

func (h *eofHook) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	if err == io.EOF {
		h.once.Do(h.at)
	}
	return n, err
}

// A chunk whose request ends (cancelled) after its bytes are on disk is still recorded,
// and one whose record can't be written is taken off the file again: either way the file
// holds exactly the bytes recorded, and a retry appends them once.
func TestAChunkIsRecordedOrTakenOffAgain(t *testing.T) {
	s := testServer(t)
	v := viewer{UserID: "user-1"}
	start := httptest.NewRecorder()
	s.startUpload(start, httptest.NewRequest(http.MethodPost, "/api/uploads", bytes.NewReader([]byte(`{"name":"sample.pdf","size":8}`))), v)
	var up struct {
		ID string `json:"upload_id"`
	}
	if err := json.Unmarshal(start.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}
	put := func(offset string, body io.Reader, ctx context.Context) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, "/api/uploads/"+up.ID+"?offset="+offset, body).WithContext(ctx)
		r.SetPathValue("upload_id", up.ID)
		w := httptest.NewRecorder()
		s.putUploadChunk(w, r, v)
		return w
	}
	state := func() (string, int64) {
		got, err := os.ReadFile(s.partPath(up.ID))
		if err != nil {
			t.Fatal(err)
		}
		var received int64
		if err := s.c.DB.QueryRow(`SELECT received_bytes FROM uploads WHERE id = $1`, up.ID).Scan(&received); err != nil {
			t.Fatal(err)
		}
		return string(got), received
	}

	// The client goes away once the chunk is read.
	ctx, cancel := context.WithCancel(context.Background())
	put("0", &eofHook{r: bytes.NewReader([]byte("%PDF")), at: cancel}, ctx)
	if got, received := state(); got != "%PDF" || received != 4 {
		t.Fatalf("after a cancelled chunk: %q with %d recorded", got, received)
	}
	if w := put("0", bytes.NewReader([]byte("%PDF")), context.Background()); w.Code != http.StatusConflict {
		t.Fatalf("a retry of a recorded chunk: %d %s", w.Code, w.Body)
	}

	// The record can't be written (the database is gone) once the chunk is read.
	db := s.c.DB
	closed, err := sql.Open("pgx", "postgres://nobody@127.0.0.1:1/none?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	w := put("4", &eofHook{r: bytes.NewReader([]byte("-1.7")), at: func() { s.c.DB = closed }}, context.Background())
	s.c.DB = db
	if w.Code == http.StatusOK {
		t.Fatal("a chunk whose record failed answered 200")
	}
	if got, received := state(); got != "%PDF" || received != 4 {
		t.Fatalf("after a failed record: %q with %d recorded", got, received)
	}
	if w := put("4", bytes.NewReader([]byte("-1.7")), context.Background()); w.Code != http.StatusOK {
		t.Fatalf("the retry: %d %s", w.Code, w.Body)
	}
	if got, received := state(); got != "%PDF-1.7" || received != 8 {
		t.Fatalf("after the retry: %q with %d recorded", got, received)
	}
}

// fakeCore answers the core calls Save and Save As make, as the core would: a file
// f-1 on matter m-1, staged uploads, new versions and new files. A version or file
// whose bytes hash to fail is refused.
type fakeCore struct {
	fail string
	// settings are the firm's module settings; settingsDown makes their read fail.
	settings     []map[string]any
	settingsDown bool
	mu           sync.Mutex
	sums         map[string]string
	upSizes      map[string]int64
	// versions are the versions written to each file, oldest first, with the bytes each
	// holds, so Save's "already a version" check and the durability tests can read them.
	versions map[string][]fakeVersion
	// staging, when set, runs while an upload is staged, with the core's lock held.
	staging func()
	n       int
}

// fakeVersion is one version fakeCore wrote: its id and the bytes' SHA-256 and size.
type fakeVersion struct {
	id     string
	sha256 string
	size   int64
}

// versionList copies a file's versions, oldest first, under the lock.
func (c *fakeCore) versionList(fileID string) []fakeVersion {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]fakeVersion{}, c.versions[fileID]...)
}

func (c *fakeCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sums == nil {
		c.sums = map[string]string{}
	}
	upload := func(body map[string]any) string { return c.sums[body["upload_id"].(string)] }
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/modules/"+moduleID+"/settings":
		if c.settingsDown {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if c.settings == nil {
			c.settings = []map[string]any{}
		}
		writeJSON(w, http.StatusOK, c.settings)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/files/f-1":
		resp := map[string]any{"id": "f-1", "name": "sample.pdf", "matter_id": "m-1"}
		if vs := c.versions["f-1"]; len(vs) > 0 {
			resp["current_version_id"] = vs[len(vs)-1].id
		}
		writeJSON(w, http.StatusOK, resp)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/files/f-1/versions":
		data := []map[string]any{}
		for i, v := range c.versions["f-1"] {
			data = append(data, map[string]any{"id": v.id, "file_id": "f-1", "number": i + 1, "size_bytes": v.size, "sha256": v.sha256, "media_type": "application/pdf", "created_at": "2026-12-18T00:00:00Z"})
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": data, "page": map[string]any{"next_cursor": nil}})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/matters/m-1":
		writeJSON(w, http.StatusOK, map[string]any{"id": "m-1", "name": "Sample v. Placeholder"})
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/file-uploads":
		c.n++
		id := "up-" + strconv.Itoa(c.n)
		c.sums[id] = body["sha256"].(string)
		if sz, ok := body["size_bytes"].(float64); ok {
			if c.upSizes == nil {
				c.upSizes = map[string]int64{}
			}
			c.upSizes[id] = int64(sz)
		}
		if c.staging != nil {
			c.staging()
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id})
	case r.Method == http.MethodPut || strings.HasSuffix(r.URL.Path, "/complete"):
		writeJSON(w, http.StatusOK, map[string]any{})
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/files/f-1/versions":
		if upload(body) == c.fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		c.n++
		vid := "v-" + strconv.Itoa(c.n)
		up := body["upload_id"].(string)
		if c.versions == nil {
			c.versions = map[string][]fakeVersion{}
		}
		c.versions["f-1"] = append(c.versions["f-1"], fakeVersion{id: vid, sha256: c.sums[up], size: c.upSizes[up]})
		writeJSON(w, http.StatusOK, map[string]any{"id": vid, "file_id": "f-1", "number": len(c.versions["f-1"]), "size_bytes": c.upSizes[up], "sha256": c.sums[up], "media_type": "application/pdf", "created_at": "2026-12-18T00:00:00Z"})
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/files":
		if upload(body) == c.fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		c.n++
		writeJSON(w, http.StatusOK, map[string]any{"id": "f-new-" + strconv.Itoa(c.n), "current_version_id": "v-" + strconv.Itoa(c.n)})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// Two saves of one document take turns: a Save whose publishing overlaps another
// Save's or Save As's leaves the document saved only when its working copy holds the
// bytes that were published.
func TestSavesOfOneDocumentTakeTurns(t *testing.T) {
	for _, second := range []string{"save", "save-as"} {
		t.Run(second, func(t *testing.T) {
			s := testServer(t)
			ctx := context.Background()
			core := &fakeCore{}
			srv := httptest.NewServer(core)
			t.Cleanup(srv.Close)
			s.c.Core = srv.URL
			d, err := s.newDoc(ctx, docRow{UserID: "user-1", Name: "sample.pdf", Origin: "file",
				FileID: sql.NullString{String: "f-1", Valid: true}, MatterID: sql.NullString{String: "m-1", Valid: true}}, writePDF(t, s, "opened"))
			if err != nil {
				t.Fatal(err)
			}
			v := viewer{UserID: "user-1", Token: "tok"}
			first, later := []byte(pdfMagic+" first"), []byte(pdfMagic+" second")
			_, core.fail, _ = sumOf(later)
			save := func(path string, body []byte) *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
				r.SetPathValue("id", d.ID)
				w := httptest.NewRecorder()
				if strings.Contains(path, "matter_id") {
					s.saveDocumentAs(w, r, v)
				} else {
					s.saveDocument(w, r, v)
				}
				return w
			}
			secondPath := "/api/documents/" + d.ID + "/save"
			if second == "save-as" {
				secondPath = "/api/documents/" + d.ID + "/save-as?matter_id=m-1"
			}
			// The first save has published its bytes; the second one starts then and
			// either finishes (failing to publish) or waits for the first.
			secondDone := make(chan *httptest.ResponseRecorder, 1)
			waiting := make(chan struct{}, 1)
			s.docWaiting = func(string) { waiting <- struct{}{} }
			var once sync.Once
			s.docPublished = func(string) {
				once.Do(func() {
					go func() { secondDone <- save(secondPath, later) }()
					select {
					case w := <-secondDone:
						secondDone <- w
					case <-waiting:
					}
				})
			}
			if w := save("/api/documents/"+d.ID+"/save", first); w.Code != http.StatusOK {
				t.Fatalf("first save: %d %s", w.Code, w.Body)
			}
			if w := <-secondDone; w.Code == http.StatusOK {
				t.Fatalf("second save: %d %s, want it refused", w.Code, w.Body)
			}
			var dirty bool
			if err := s.c.DB.QueryRowContext(ctx, `SELECT dirty FROM workspace_documents WHERE id = $1`, d.ID).Scan(&dirty); err != nil {
				t.Fatal(err)
			}
			working, err := os.ReadFile(s.docPath(d.ID))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(working, later) || !dirty {
				t.Fatalf("working copy %q, dirty %v: want the unpublished second bytes, marked unsaved", working, dirty)
			}
		})
	}
}

// A Save whose version write fails keeps the edits in the working copy and has already
// dropped the draft, and a retry writes exactly one version holding those edits: no lost
// edits, no duplicate, and the failed write left no half version behind.
func TestSaveRetryAfterACoreFailureWritesOneVersion(t *testing.T) {
	s := testServer(t)
	ctx := context.Background()
	core := &fakeCore{}
	srv := httptest.NewServer(core)
	t.Cleanup(srv.Close)
	s.c.Core = srv.URL
	d, err := s.newDoc(ctx, docRow{UserID: "user-1", Name: "sample.pdf", Origin: "file",
		FileID: sql.NullString{String: "f-1", Valid: true}, MatterID: sql.NullString{String: "m-1", Valid: true}}, writePDF(t, s, "base"))
	if err != nil {
		t.Fatal(err)
	}
	// A draft is present, as the app leaves when it has pending edits.
	if err := os.WriteFile(s.draftPath(d.ID), []byte(`{"pendingEdits":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	v := viewer{UserID: "user-1", Token: "tok"}
	edited := []byte(pdfMagic + " edited for Avery Sample")
	_, failSha, _ := sumOf(edited)
	core.fail = failSha
	save := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/documents/"+d.ID+"/save", bytes.NewReader(edited))
		r.SetPathValue("id", d.ID)
		w := httptest.NewRecorder()
		s.saveDocument(w, r, v)
		return w
	}
	// The version write fails (core 503 maps to 502 IO_ERROR): the edits stay in the
	// working copy, the draft has already gone (it went before the write), and no version
	// was written.
	if w := save(); w.Code != http.StatusBadGateway {
		t.Fatalf("failed save: %d %s", w.Code, w.Body)
	}
	if got := core.versionList("f-1"); len(got) != 0 {
		t.Fatalf("a failed save wrote %d versions, want 0", len(got))
	}
	if _, err := os.Stat(s.draftPath(d.ID)); !os.IsNotExist(err) {
		t.Fatalf("the draft after a failed save: %v", err)
	}
	working, err := os.ReadFile(s.docPath(d.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(working, edited) {
		t.Fatalf("working copy %q, want the edited bytes", working)
	}
	dirtyOf := func() bool {
		var dirty bool
		if err := s.c.DB.QueryRowContext(ctx, `SELECT dirty FROM workspace_documents WHERE id = $1`, d.ID).Scan(&dirty); err != nil {
			t.Fatal(err)
		}
		return dirty
	}
	if !dirtyOf() {
		t.Fatal("the working copy after a failed save is not marked unsaved")
	}

	// The retry writes exactly one version, holding the edited bytes.
	core.fail = ""
	if w := save(); w.Code != http.StatusOK {
		t.Fatalf("retry: %d %s", w.Code, w.Body)
	}
	got := core.versionList("f-1")
	if len(got) != 1 {
		t.Fatalf("the retry left %d versions, want 1", len(got))
	}
	if _, wantSha, _ := sumOf(edited); got[0].sha256 != wantSha {
		t.Fatalf("the version holds %s, want the edited bytes %s", got[0].sha256, wantSha)
	}
	var versionID sql.NullString
	if err := s.c.DB.QueryRowContext(ctx, `SELECT version_id FROM workspace_documents WHERE id = $1`, d.ID).Scan(&versionID); err != nil {
		t.Fatal(err)
	}
	if !versionID.Valid || versionID.String != got[0].id {
		t.Fatalf("the document points at %q, want %q", versionID.String, got[0].id)
	}
	if dirtyOf() {
		t.Fatal("the document is still marked unsaved after a successful save")
	}
}

// Saving the same bytes twice writes one version: the second save finds its bytes already
// are a version and reuses it, so a save with no change adds nothing.
func TestSavingIdenticalBytesTwiceWritesNoSecondVersion(t *testing.T) {
	s := testServer(t)
	core := &fakeCore{}
	srv := httptest.NewServer(core)
	t.Cleanup(srv.Close)
	s.c.Core = srv.URL
	d, err := s.newDoc(context.Background(), docRow{UserID: "user-1", Name: "sample.pdf", Origin: "file",
		FileID: sql.NullString{String: "f-1", Valid: true}, MatterID: sql.NullString{String: "m-1", Valid: true}}, writePDF(t, s, "base"))
	if err != nil {
		t.Fatal(err)
	}
	v := viewer{UserID: "user-1", Token: "tok"}
	same := []byte(pdfMagic + " the same bytes")
	save := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/documents/"+d.ID+"/save", bytes.NewReader(same))
		r.SetPathValue("id", d.ID)
		w := httptest.NewRecorder()
		s.saveDocument(w, r, v)
		return w
	}
	if w := save(); w.Code != http.StatusOK {
		t.Fatalf("first save: %d %s", w.Code, w.Body)
	}
	if w := save(); w.Code != http.StatusOK {
		t.Fatalf("second save: %d %s", w.Code, w.Body)
	}
	if got := core.versionList("f-1"); len(got) != 1 {
		t.Fatalf("two identical saves left %d versions, want 1", len(got))
	}
	// Saving different bytes creates v2, and reverting back to the first bytes writes a
	// new v3 instead of silently reusing historical v1 while leaving v2 current.
	other := []byte(pdfMagic + " newer bytes")
	saveBytes := func(body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/documents/"+d.ID+"/save", bytes.NewReader(body))
		r.SetPathValue("id", d.ID)
		w := httptest.NewRecorder()
		s.saveDocument(w, r, v)
		return w
	}
	if w := saveBytes(other); w.Code != http.StatusOK {
		t.Fatalf("newer save: %d %s", w.Code, w.Body)
	}
	if w := saveBytes(same); w.Code != http.StatusOK {
		t.Fatalf("revert save: %d %s", w.Code, w.Body)
	}
	if got := core.versionList("f-1"); len(got) != 3 {
		t.Fatalf("revert save left %d versions, want 3", len(got))
	}
}

// Two people have the same version open. The second to save is told about the first one's
// version and nothing of theirs is written or lost; naming that version saves on top of
// it, and a version nobody told them about is refused again.
func TestSaveOverANewerVersionAsksFirst(t *testing.T) {
	s := testServer(t)
	core := &fakeCore{}
	srv := httptest.NewServer(core)
	t.Cleanup(srv.Close)
	s.c.Core = srv.URL
	pdf := func(text string) []byte { return []byte(pdfMagic + " " + text) }
	_, sum, _ := sumOf(pdf("opened"))
	core.versions = map[string][]fakeVersion{"f-1": {{id: "v-opened", sha256: sum}}}
	open := func(user string) docRow {
		d, err := s.newDoc(context.Background(), docRow{UserID: user, Name: "sample.pdf", Origin: "file",
			FileID: sql.NullString{String: "f-1", Valid: true}, VersionID: sql.NullString{String: "v-opened", Valid: true},
			MatterID: sql.NullString{String: "m-1", Valid: true}}, writePDF(t, s, "opened"))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	save := func(d docRow, query string, body []byte) (int, string, newerVersion) {
		r := httptest.NewRequest(http.MethodPost, "/api/documents/"+d.ID+"/save"+query, bytes.NewReader(body))
		r.SetPathValue("id", d.ID)
		w := httptest.NewRecorder()
		s.saveDocument(w, r, viewer{UserID: d.UserID, Token: "tok"})
		var out struct {
			Error struct {
				Code    string       `json:"code"`
				Details newerVersion `json:"details"`
			} `json:"error"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.Error.Code, out.Error.Details
	}
	count := func() int { return len(core.versionList("f-1")) }

	first, second := open("user-1"), open("user-2")
	if err := os.WriteFile(s.draftPath(second.ID), []byte(`{"pendingEdits":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := save(first, "", pdf("theirs")); code != http.StatusOK {
		t.Fatalf("the first save: %d", code)
	}
	// Their own later saves go on: each one is the version they last saved.
	if code, _, _ := save(first, "", pdf("theirs again")); code != http.StatusOK {
		t.Fatalf("the first person's next save: %d", code)
	}
	newest := core.versionList("f-1")[2].id
	code, reason, newer := save(second, "", pdf("mine"))
	if code != http.StatusConflict || reason != "NEWER_VERSION" || newer.VersionID != newest || newer.Number != 3 || newer.SavedAt == "" {
		t.Fatalf("a save over a newer version: %d %s %+v", code, reason, newer)
	}
	if n := count(); n != 3 {
		t.Fatalf("a refused save left %d versions", n)
	}
	if got, err := os.ReadFile(s.docPath(second.ID)); err != nil || string(got) != string(pdf("opened")) {
		t.Fatalf("a refused save changed the working copy: %q %v", got, err)
	}
	if _, err := os.Stat(s.draftPath(second.ID)); err != nil {
		t.Fatalf("a refused save dropped the draft: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(s.tmpFile()), "*")); len(left) != 0 {
		t.Fatalf("a refused save left temporary files: %v", left)
	}
	// An empty body (the working copy as it is) is checked too.
	if code, reason, _ := save(second, "", nil); code != http.StatusConflict || reason != "NEWER_VERSION" {
		t.Fatalf("an empty-body save over a newer version: %d %s", code, reason)
	}

	// Yet another version comes in before they answer: they are told again.
	if code, _, _ := save(first, "", pdf("theirs, third")); code != http.StatusOK {
		t.Fatalf("the first person's third save: %d", code)
	}
	code, reason, newer = save(second, "?replace_version="+newest, pdf("mine"))
	if code != http.StatusConflict || reason != "NEWER_VERSION" || newer.Number != 4 {
		t.Fatalf("a save over a version they weren't told about: %d %s %+v", code, reason, newer)
	}
	if code, _, _ := save(second, "?replace_version="+newer.VersionID, pdf("mine")); code != http.StatusOK || count() != 5 {
		t.Fatalf("saving on top: %d, %d versions", code, count())
	}
	// The same bytes as the newest version are no conflict and add nothing.
	if code, _, _ := save(first, "", pdf("mine")); code != http.StatusOK || count() != 5 {
		t.Fatalf("saving the newest version's own bytes: %d, %d versions", code, count())
	}
}

// Someone adds a version elsewhere in Togavsu after a Save looked at the file and while
// its bytes are still being staged: the Save is refused, and the work stays in the working
// copy, unsaved.
func TestSaveSeesAVersionAddedWhileItStages(t *testing.T) {
	s := testServer(t)
	core := &fakeCore{versions: map[string][]fakeVersion{"f-1": {{id: "v-opened", sha256: "opened"}}}}
	core.staging = func() {
		core.versions["f-1"] = append(core.versions["f-1"], fakeVersion{id: "v-elsewhere", sha256: "elsewhere"})
		core.staging = nil
	}
	srv := httptest.NewServer(core)
	t.Cleanup(srv.Close)
	s.c.Core = srv.URL
	d, err := s.newDoc(context.Background(), docRow{UserID: "user-1", Name: "sample.pdf", Origin: "file",
		FileID: sql.NullString{String: "f-1", Valid: true}, VersionID: sql.NullString{String: "v-opened", Valid: true},
		MatterID: sql.NullString{String: "m-1", Valid: true}}, writePDF(t, s, "opened"))
	if err != nil {
		t.Fatal(err)
	}
	mine := []byte(pdfMagic + " mine")
	save := func(query string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/documents/"+d.ID+"/save"+query, bytes.NewReader(mine))
		r.SetPathValue("id", d.ID)
		w := httptest.NewRecorder()
		s.saveDocument(w, r, viewer{UserID: "user-1", Token: "tok"})
		return w
	}
	if w := save(""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"v-elsewhere"`) {
		t.Fatalf("a save over a version added while it staged: %d %s", w.Code, w.Body)
	}
	if n := len(core.versionList("f-1")); n != 2 {
		t.Fatalf("the refused save left %d versions", n)
	}
	var dirty bool
	if err := s.c.DB.QueryRow(`SELECT dirty FROM workspace_documents WHERE id = $1`, d.ID).Scan(&dirty); err != nil || !dirty {
		t.Fatalf("the refused save isn't kept as unsaved work: %v %v", dirty, err)
	}
	if got, err := os.ReadFile(s.docPath(d.ID)); err != nil || string(got) != string(mine) {
		t.Fatalf("the refused save's work: %q %v", got, err)
	}
	if w := save("?replace_version=v-elsewhere"); w.Code != http.StatusOK || len(core.versionList("f-1")) != 3 {
		t.Fatalf("saving on top: %d %s", w.Code, w.Body)
	}
}

// Two people save the same file at the same moment: one version is written and the other
// person is told about it.
func TestTwoSavesAtOnceWriteOneVersion(t *testing.T) {
	s := testServer(t)
	core := &fakeCore{versions: map[string][]fakeVersion{"f-1": {{id: "v-opened", sha256: "opened"}}}}
	srv := httptest.NewServer(core)
	t.Cleanup(srv.Close)
	s.c.Core = srv.URL
	const people = 6
	codes := make(chan int, people)
	start := make(chan struct{})
	for i := range people {
		d, err := s.newDoc(context.Background(), docRow{UserID: "user-" + strconv.Itoa(i), Name: "sample.pdf", Origin: "file",
			FileID: sql.NullString{String: "f-1", Valid: true}, VersionID: sql.NullString{String: "v-opened", Valid: true},
			MatterID: sql.NullString{String: "m-1", Valid: true}}, writePDF(t, s, "opened"))
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			r := httptest.NewRequest(http.MethodPost, "/api/documents/"+d.ID+"/save", bytes.NewReader([]byte(pdfMagic+" from "+d.UserID)))
			r.SetPathValue("id", d.ID)
			w := httptest.NewRecorder()
			s.saveDocument(w, r, viewer{UserID: d.UserID, Token: "tok"})
			codes <- w.Code
		}()
	}
	close(start)
	saved := 0
	for range people {
		switch code := <-codes; code {
		case http.StatusOK:
			saved++
		case http.StatusConflict:
		default:
			t.Errorf("a save at the same moment: %d", code)
		}
	}
	if n := len(core.versionList("f-1")); saved != 1 || n != 2 {
		t.Fatalf("%d saves went through and the file has %d versions, want 1 and 2", saved, n)
	}
}

// A successful save drops the draft, as the documents contract says.
func TestSaveDropsTheDraft(t *testing.T) {
	s := testServer(t)
	core := &fakeCore{}
	srv := httptest.NewServer(core)
	t.Cleanup(srv.Close)
	s.c.Core = srv.URL
	d, err := s.newDoc(context.Background(), docRow{UserID: "user-1", Name: "sample.pdf", Origin: "file",
		FileID: sql.NullString{String: "f-1", Valid: true}, MatterID: sql.NullString{String: "m-1", Valid: true}}, writePDF(t, s, "base"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.draftPath(d.ID), []byte(`{"pendingEdits":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/documents/"+d.ID+"/save", bytes.NewReader([]byte(pdfMagic+" saved")))
	r.SetPathValue("id", d.ID)
	w := httptest.NewRecorder()
	s.saveDocument(w, r, viewer{UserID: "user-1", Token: "tok"})
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(s.draftPath(d.ID)); !os.IsNotExist(err) {
		t.Fatalf("the draft after a save: %v", err)
	}
}

// The orphan pass removes no folder when the document list it read was cut short.
func TestOrphanPassKeepsDocumentsWhenTheListIsCutShort(t *testing.T) {
	s := testServer(t)
	d, err := s.newDoc(context.Background(), docRow{UserID: "user-1", Name: "live.pdf", Origin: "upload"}, writePDF(t, s, "live"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.docsListed = func(rows *sql.Rows) {
		cancel()
		for rows.Err() == nil {
			runtime.Gosched()
		}
	}
	if err := s.sweepOrphanDocs(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("orphan pass: %v, want the cancellation", err)
	}
	if _, err := os.Stat(s.docPath(d.ID)); err != nil {
		t.Fatalf("the live document's working copy: %v", err)
	}
	// Failure path: a full list still removes a folder with no record.
	s.docsListed = nil
	stray := filepath.Join(s.c.WorkRoot, docsDir, "stray")
	if err := os.MkdirAll(stray, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.sweepOrphanDocs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Fatalf("stray folder: %v, want it removed", err)
	}
	if _, err := os.Stat(s.docPath(d.ID)); err != nil {
		t.Fatalf("the live document's working copy: %v", err)
	}
}

func sumOf(b []byte) (int64, string, error) {
	h := sha256.Sum256(b)
	return int64(len(b)), hex.EncodeToString(h[:]), nil
}

// The documents list leaves out a document whose core file the viewer no longer
// reaches, as opening it would, and marks none of them used.
func TestTheDocumentListLeavesOutDocumentsTheViewerNoLongerReaches(t *testing.T) {
	s := testServer(t)
	ctx := context.Background()
	srv := httptest.NewServer(&fakeCore{})
	t.Cleanup(srv.Close)
	s.c.Core = srv.URL
	add := func(name, fileID string) docRow {
		d := docRow{UserID: "user-1", Name: name, Origin: "upload"}
		if fileID != "" {
			d.Origin = "file"
			d.FileID = sql.NullString{String: fileID, Valid: true}
		}
		d, err := s.newDoc(ctx, d, writePDF(t, s, name))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	open := add("open.pdf", "f-1")
	gone := add("gone.pdf", "f-gone")
	local := add("local.pdf", "")
	used := func(id string) time.Time {
		var at time.Time
		if err := s.c.DB.QueryRowContext(ctx, `SELECT last_used_at FROM workspace_documents WHERE id = $1`, id).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	before := used(gone.ID)
	docs, err := s.recentDocs(ctx, viewer{UserID: "user-1", Token: "tok"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, d := range docs {
		listed[d.ID] = true
	}
	if !listed[open.ID] || !listed[local.ID] || listed[gone.ID] || len(docs) != 2 {
		t.Fatalf("listed %v: want the open and local documents only", listed)
	}
	if !used(gone.ID).Equal(before) {
		t.Fatal("listing marked a document used")
	}
	// Failure path: a core that can't answer fails the list rather than hide documents.
	srv.Close()
	if _, err := s.recentDocs(ctx, viewer{UserID: "user-1", Token: "tok"}, 10); err == nil {
		t.Fatal("listing with the core down: no error")
	}
}

// A cancel raio-serverd acknowledges without keeping (it isn't running the call yet)
// still ends the job cancelled: one cancelled before its call never starts it, one
// cancelled while the call starts ends cancelled, and one nobody cancels succeeds.
func TestACancelBeforeOrDuringTheServerdCallIsKept(t *testing.T) {
	for _, when := range []string{"before", "during", "never"} {
		t.Run(when, func(t *testing.T) {
			s := testServer(t)
			v := viewer{UserID: "user-1", Token: "tok"}
			d, err := s.newDoc(context.Background(), docRow{UserID: "user-1", Name: "sample.pdf", Origin: "upload"}, writePDF(t, s, "sample"))
			if err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			opsCalled := false
			configuring := make(chan struct{})
			release := make(chan struct{})
			fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/config":
					if when == "before" {
						close(configuring)
						<-release
					}
					_, _ = w.Write([]byte(`{"ok":true}`))
				case strings.HasPrefix(r.URL.Path, "/cancel/"):
					// Acknowledged, not kept: no call of that id is running here.
					_, _ = w.Write([]byte(`{"ok":true}`))
				case r.URL.Path == "/ops/compress":
					mu.Lock()
					opsCalled = true
					mu.Unlock()
					var call struct {
						JobID string `json:"job_id"`
					}
					_ = json.NewDecoder(r.Body).Decode(&call)
					if when == "during" {
						if err := s.cancelJobByID(context.Background(), v, call.JobID); err != nil {
							t.Error(err)
						}
					}
					w.Header().Set("Content-Type", "application/x-ndjson")
					_, _ = w.Write([]byte(`{"result":{"ok":true}}` + "\n"))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(fake.Close)
			s.c.Serverd = &serverd.Client{Endpoint: func(context.Context) (string, string, error) { return fake.URL, "token", nil }}
			r := httptest.NewRequest(http.MethodPost, "/host/path_op_compress", nil)
			w := httptest.NewRecorder()
			s.pathOpJob(w, r, v, "compress", "", map[string]any{"grant": d.ID})
			if w.Code != http.StatusAccepted {
				t.Fatalf("start: %d %s", w.Code, w.Body)
			}
			var started struct {
				JobID string `json:"job_id"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil {
				t.Fatal(err)
			}
			s.jobs.mu.Lock()
			j := s.jobs.byID[started.JobID]
			s.jobs.mu.Unlock()
			if when == "before" {
				<-configuring
				if err := s.cancelJobByID(context.Background(), v, started.JobID); err != nil {
					t.Fatal(err)
				}
				close(release)
			}
			<-j.finished
			j.mu.Lock()
			status := j.status
			j.mu.Unlock()
			mu.Lock()
			called := opsCalled
			mu.Unlock()
			want, wantCalled := jobCancelled, when == "during"
			if when == "never" {
				want, wantCalled = jobSucceeded, true
			}
			if status != want || called != wantCalled {
				t.Fatalf("job %s, raio-serverd call made %v: want %s, %v", status, called, want, wantCalled)
			}
		})
	}
}

// lastUsed sets when a document was last used.
func lastUsed(t *testing.T, s *Server, id string, at time.Time) {
	t.Helper()
	if _, err := s.c.DB.Exec(`UPDATE workspace_documents SET last_used_at = $2 WHERE id = $1`, id, at); err != nil {
		t.Fatal(err)
	}
}

func docExists(t *testing.T, s *Server, id string) bool {
	t.Helper()
	var n int
	if err := s.c.DB.QueryRow(`SELECT count(*) FROM workspace_documents WHERE id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	_, statErr := os.Stat(s.docPath(id))
	return n == 1 && statErr == nil
}

// The retention sweep runs only by the firm's retention: when the settings can't be
// read it removes nothing, rather than sweep by the shipped default.
func TestTheSweepRemovesNothingWhenTheSettingsCantBeRead(t *testing.T) {
	s := testServer(t)
	core := &fakeCore{settings: []map[string]any{{"key": "work_retention_hours", "value": "72"}}}
	srv := httptest.NewServer(core)
	t.Cleanup(srv.Close)
	s.c.Core = srv.URL
	d, err := s.newDoc(context.Background(), docRow{UserID: "user-1", Name: "kept.pdf", Origin: "upload"}, writePDF(t, s, "kept"))
	if err != nil {
		t.Fatal(err)
	}
	lastUsed(t, s, d.ID, s.now().Add(-48*time.Hour))

	core.mu.Lock()
	core.settingsDown = true
	core.mu.Unlock()
	if err := s.Sweep(context.Background()); err == nil {
		t.Fatal("sweep with the settings unread: no error")
	}
	if !docExists(t, s, d.ID) {
		t.Fatal("a document within the firm's 72 hours was removed by the 24-hour default")
	}
	core.mu.Lock()
	core.settingsDown = false
	core.mu.Unlock()
	if err := s.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !docExists(t, s, d.ID) {
		t.Fatal("a document within the firm's 72 hours was removed")
	}
	// Failure path: past the firm's retention it goes.
	lastUsed(t, s, d.ID, s.now().Add(-96*time.Hour))
	if err := s.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if docExists(t, s, d.ID) {
		t.Fatal("a document past the firm's retention was kept")
	}
}

// A document a waiting or running job reads stays past its retention until the job
// ends; one no job reads goes.
func TestSweepKeepsTheDocumentsAJobStillReads(t *testing.T) {
	s := testServer(t)
	ctx := context.Background()
	v := viewer{UserID: "user-1", Token: "tok"}
	read, err := s.newDoc(ctx, docRow{UserID: "user-1", Name: "read.pdf", Origin: "upload"}, writePDF(t, s, "read"))
	if err != nil {
		t.Fatal(err)
	}
	idle, err := s.newDoc(ctx, docRow{UserID: "user-1", Name: "idle.pdf", Origin: "upload"}, writePDF(t, s, "idle"))
	if err != nil {
		t.Fatal(err)
	}
	running := make(chan struct{})
	release := make(chan struct{})
	j, err := s.enqueue(ctx, v, "", "host", "path_op_ocr", "", "", []string{read.ID}, func(context.Context, *job) (any, error) {
		close(running)
		<-release
		return map[string]any{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-running
	old := s.now().Add(-48 * time.Hour)
	lastUsed(t, s, read.ID, old)
	lastUsed(t, s, idle.ID, old)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if !docExists(t, s, read.ID) {
		t.Fatal("the running job's document was removed")
	}
	if docExists(t, s, idle.ID) {
		t.Fatal("a document no job reads was kept past its retention")
	}
	close(release)
	<-j.finished
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if docExists(t, s, read.ID) {
		t.Fatal("the document was kept after its job ended")
	}
}

// An upload the sweep chooses as expired while a chunk is being written to it is
// kept: the sweep waits for the chunk, which records the upload as used, and then
// finds it no longer expired. An upload nobody writes to goes.
func TestSweepWaitsForAChunkBeingWritten(t *testing.T) {
	s := testServer(t)
	v := viewer{UserID: "user-1"}
	begin := func() string {
		w := httptest.NewRecorder()
		s.startUpload(w, httptest.NewRequest(http.MethodPost, "/api/uploads", bytes.NewReader([]byte(`{"name":"sample.pdf","size":8}`))), v)
		var up struct {
			ID string `json:"upload_id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &up); err != nil {
			t.Fatal(err)
		}
		if _, err := s.c.DB.Exec(`UPDATE uploads SET updated_at = $2 WHERE id = $1`, up.ID, s.now().Add(-48*time.Hour)); err != nil {
			t.Fatal(err)
		}
		return up.ID
	}
	written, idle := begin(), begin()
	exists := func(id string) bool {
		var n int
		if err := s.c.DB.QueryRow(`SELECT count(*) FROM uploads WHERE id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		_, statErr := os.Stat(s.partPath(id))
		return n == 1 && statErr == nil
	}

	chosen := make(chan struct{})
	waiting := make(chan struct{}, 1)
	s.uploadsExpiring = func([]string) { close(chosen) }
	s.uploadWaiting = func(id string) {
		if id == written {
			waiting <- struct{}{}
		}
	}
	swept := make(chan error, 1)
	// Once the chunk's bytes are on disk, the sweep runs; the chunk goes on when the
	// sweep has finished or is waiting for it.
	body := &eofHook{r: bytes.NewReader([]byte("%PDF")), at: func() {
		go func() { swept <- s.Sweep(context.Background()) }()
		<-chosen
		select {
		case err := <-swept:
			swept <- err
		case <-waiting:
		}
	}}
	r := httptest.NewRequest(http.MethodPut, "/api/uploads/"+written+"?offset=0", body)
	r.SetPathValue("upload_id", written)
	w := httptest.NewRecorder()
	s.putUploadChunk(w, r, v)
	if w.Code != http.StatusOK {
		t.Fatalf("chunk: %d %s", w.Code, w.Body)
	}
	if err := <-swept; err != nil {
		t.Fatal(err)
	}
	if !exists(written) {
		t.Fatal("the upload a chunk was written to was removed under it")
	}
	got, err := os.ReadFile(s.partPath(written))
	if err != nil || string(got) != "%PDF" {
		t.Fatalf("part file %q, %v", got, err)
	}
	if exists(idle) {
		t.Fatal("an expired upload nobody wrote to was kept")
	}
}

// When the document can't be recorded, a finished upload keeps its bytes, and finishing
// it again makes the document.
func TestAnUploadKeepsItsBytesWhenItsDocumentCantBeRecorded(t *testing.T) {
	s := testServer(t)
	v := viewer{UserID: "user-1"}
	body := []byte(pdfMagic + " uploaded")
	start := httptest.NewRecorder()
	s.startUpload(start, httptest.NewRequest(http.MethodPost, "/api/uploads", bytes.NewReader([]byte(`{"name":"sample.pdf","size":`+strconv.Itoa(len(body))+`}`))), v)
	var up struct {
		ID string `json:"upload_id"`
	}
	if err := json.Unmarshal(start.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}
	put := httptest.NewRequest(http.MethodPut, "/api/uploads/"+up.ID+"?offset=0", bytes.NewReader(body))
	put.SetPathValue("upload_id", up.ID)
	w := httptest.NewRecorder()
	s.putUploadChunk(w, put, v)
	if w.Code != http.StatusOK {
		t.Fatalf("chunk: %d %s", w.Code, w.Body)
	}
	finish := func(ctx context.Context) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/uploads/"+up.ID+"/finish", nil).WithContext(ctx)
		r.SetPathValue("upload_id", up.ID)
		w := httptest.NewRecorder()
		s.finishUpload(w, r, v)
		return w
	}
	// The request ends once the file is in its document folder, before the row is written.
	ctx, cancel := context.WithCancel(context.Background())
	s.docPlaced = func(string) { cancel() }
	if w := finish(ctx); w.Code < 400 {
		t.Fatalf("finish with the record failing: %d %s", w.Code, w.Body)
	}
	got, err := os.ReadFile(s.partPath(up.ID))
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("the upload's bytes after a failed finish: %q, %v", got, err)
	}
	// Failure path cleared: finishing again makes the document.
	s.docPlaced = nil
	w = finish(context.Background())
	if w.Code != http.StatusCreated {
		t.Fatalf("finish again: %d %s", w.Code, w.Body)
	}
	var d struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(s.docPath(d.ID)); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("document holds %q, %v", got, err)
	}
}
