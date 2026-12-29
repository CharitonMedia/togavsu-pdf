// Package server is the PDF module's front door: context tokens and roles, the core's
// Files API (open a version as a working copy, save a new version, Save As and output
// publishing), the work folder and its retention, chunked uploads, the job queue, the
// host commands the RaioPDF app calls, preferences, court packs, templates, the engine
// proxy, the module pages and the OpenAPI document. Every PDF operation runs in
// raio-serverd (internal/serverd); this package never reads a core file outside a
// viewer's own call.
package server

import (
	"context"
	"database/sql"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu-pdf/internal/modkit"
	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

const (
	moduleID = pdf.ID
	prefix   = pdf.Prefix
)

// DefaultUIDir is where the image puts the built RaioPDF app.
const DefaultUIDir = "/usr/share/togavsu-pdf/ui"

// DefaultWorkRoot is the manifest's container.data_dir.
const DefaultWorkRoot = "/var/lib/togavsu-pdf"

// QuiescePath is the manifest's container.quiesce.
const QuiescePath = "/quiesce"

// Config is what the container gets: the core's address, its secrets, its own database
// login, raio-serverd, and where things live on disk.
type Config struct {
	Core          string
	Token         string
	WebhookSecret string
	DB            *sql.DB
	HTTP          *http.Client
	// Serverd calls raio-serverd.
	Serverd *serverd.Client
	// WorkRoot is the work folder (docs/, jobs/, tmp/).
	WorkRoot string
	// PacksDir holds RaioPDF's bundled court packs and packs.manifest.json.
	PacksDir string
	// UIDir holds the built RaioPDF app served at /app/.
	UIDir string
	Now   func() time.Time
	// Log receives the module's log lines. It never gets a password, a token or a
	// document's text.
	Log *log.Logger
	// NoBackground turns off the retention sweeper's timer (tests call Sweep).
	NoBackground bool
}

// Server is the module's HTTP server.
type Server struct {
	c        Config
	q        *modulekit.Quiescer
	defaults map[string]string
	jobs     *queue
	diag     *diagRing

	cfgMu      sync.Mutex
	lastLimits map[string]int
	// limitsInstance is the raio-serverd process lastLimits went to (its address and
	// per-start token).
	limitsInstance string

	// uploads serializes the requests on one chunked upload, and its removal by the
	// retention sweep (lockUpload).
	uploads keyLocks
	// uploadWaiting, when set (tests only), runs when a request or the sweep finds an
	// upload's lock held and is about to wait for it.
	uploadWaiting func(id string)
	// docLocks serializes the requests that put new bytes in one document's working
	// copy and publish it (Save, Save As), so one can't mark the document saved while
	// its working copy holds the other's bytes.
	docLocks keyLocks
	// fileLocks serializes Save on one core file across the people who have it open, so
	// two saves at once can't both find that nobody saved a newer version. It is taken
	// after the document's lock.
	fileLocks keyLocks
	// docWaiting, when set (tests only), runs when a request finds a document's lock
	// held and is about to wait for it.
	docWaiting func(id string)
	// docPublished, when set (tests only), runs in Save and Save As after the working
	// copy is published and before the document is marked saved.
	docPublished func(id string)

	// docMu keeps the retention sweep's orphan pass from seeing a document folder that
	// newDoc has made but not yet recorded: newDoc holds it shared from making the folder
	// to inserting the row, and the orphan pass holds it exclusively.
	docMu sync.RWMutex
	// docPlaced, when set (tests only), runs in newDoc after the working copy is in
	// its folder and before its row is inserted.
	docPlaced func(id string)
	// held counts, per document, the waiting and running jobs whose arguments name it;
	// the retention sweep keeps a held document whatever its last use.
	heldMu sync.Mutex
	held   map[string]int
	// docsExpiring, when set (tests only), runs in the retention sweep between choosing
	// the expired documents and removing them.
	docsExpiring func(ids []string)
	// uploadsExpiring, when set (tests only), runs in the retention sweep between
	// choosing the expired uploads and removing them.
	uploadsExpiring func(ids []string)
	// docsListed, when set (tests only), runs in the orphan pass after the document
	// records are queried and before they are read.
	docsListed func(rows *sql.Rows)

	// prints holds the one-time print tokens (autosave.go, Print).
	prints printStore

	stop chan struct{}
	wg   sync.WaitGroup
}

// New prepares the work folder, marks jobs a previous process left running as failed,
// and starts the job dispatcher and the retention sweeper.
func New(c Config) (*Server, error) {
	if c.HTTP == nil {
		c.HTTP = http.DefaultClient
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Log == nil {
		c.Log = log.New(io.Discard, "", zero)
	}
	if c.WorkRoot == "" {
		c.WorkRoot = DefaultWorkRoot
	}
	if c.UIDir == "" {
		c.UIDir = DefaultUIDir
	}
	if c.PacksDir == "" {
		c.PacksDir = DefaultPacksDir
	}
	root, err := filepath.Abs(c.WorkRoot)
	if err != nil {
		return nil, err
	}
	c.WorkRoot = root
	for _, d := range []string{docsDir, jobsDir, tmpDir} {
		if err := os.MkdirAll(filepath.Join(root, d), dirMode); err != nil {
			return nil, err
		}
	}
	defaults, err := pdf.SettingDefaults()
	if err != nil {
		return nil, err
	}
	q := modulekit.NewQuiescer(c.WebhookSecret)
	q.Path = QuiescePath
	s := &Server{c: c, q: q, defaults: defaults, diag: newDiagRing(), stop: make(chan struct{})}
	s.jobs = newQueue(s)
	if c.DB != nil {
		if err := s.recoverJobs(context.Background()); err != nil {
			return nil, err
		}
	}
	s.wg.Add(one)
	go s.jobs.dispatch()
	if !c.NoBackground {
		s.wg.Add(one)
		go s.sweeper()
	}
	return s, nil
}

// Close stops the dispatcher and the sweeper. Running jobs end with their context.
func (s *Server) Close() {
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
	s.jobs.stopAll()
	s.wg.Wait()
}

// Quiescer is the module's quiesce state, for background work outside a request.
func (s *Server) Quiescer() *modulekit.Quiescer { return s.q }

// Handler serves every page and endpoint, the quiesce call, the built app and the
// health check.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	holdFree := map[string]bool{}
	for _, rt := range s.routes() {
		pattern := rt.Method + " " + rt.Path
		if rt.Method == "*" {
			pattern = rt.Path
		}
		m.HandleFunc(pattern, rt.handler)
		if rt.OwnHold {
			holdFree[pattern] = true
		}
	}
	m.Handle("POST "+QuiescePath, s.q.Handler())
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	m.HandleFunc("GET /static/{name}", s.static)
	hold := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := m.Handler(r)
		switch {
		case r.Method == http.MethodGet, r.Method == http.MethodHead, r.Method == http.MethodOptions, r.URL.Path == QuiescePath, holdFree[pattern]:
			m.ServeHTTP(w, r)
			return
		}
		done, err := s.q.Begin(r.Context())
		if err != nil {
			http.Error(w, "paused for a backup", http.StatusServiceUnavailable)
			return
		}
		defer done()
		m.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), heldKey{}, true)))
	})
	return opaqueCORS(methodOverride(hold))
}

// heldKey marks a request the handler wrapper already holds against a backup.
type heldKey struct{}

// begin holds one unit of writing against a backup (modulekit.Quiescer.Begin). Routes
// marked OwnHold, GET handlers that write and background work call it around each
// write. Inside a request the wrapper already holds, it holds nothing more: a second
// hold would wait on the quiesce that waits on the first.
func (s *Server) begin(ctx context.Context) (func(), error) {
	if ctx.Value(heldKey{}) != nil {
		return func() {}, nil
	}
	return s.q.Begin(ctx)
}

func (s *Server) now() time.Time { return s.c.Now().UTC() }

func (s *Server) newID() string { return modkit.NewID(s.c.Now()) }

func (s *Server) logf(format string, args ...any) { s.c.Log.Printf(format, args...) }

// guard verifies the viewer and refuses roles the module doesn't serve with 404, and
// admin endpoints to everyone but admins with 404.
func (s *Server) guard(admin bool, h func(http.ResponseWriter, *http.Request, viewer)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := s.viewer(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !v.firm() || (admin && !v.admin()) {
			s.fail(w, r, notFound())
			return
		}
		h(w, r, v)
	}
}

// static serves the pages' one stylesheet and one script.
func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("name"))
	if name != "style.css" && name != "app.js" {
		http.NotFound(w, r)
		return
	}
	b, err := fs.ReadFile(pdf.Pages(), name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if filepath.Ext(name) == ".css" {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	}
	_, _ = w.Write(b)
}

// keyLocks hands out one lock per key (an upload, a document), kept while a request
// holds or waits for it.
type keyLocks struct {
	mu sync.Mutex
	m  map[string]*keyLock
}

type keyLock struct {
	mu   sync.Mutex
	refs int
}

// lock holds the key's lock until the returned func is called. waiting, when set, runs
// before it waits for a lock another request holds.
func (k *keyLocks) lock(key string, waiting func(string)) func() {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[string]*keyLock{}
	}
	l := k.m[key]
	if l == nil {
		l = &keyLock{}
		k.m[key] = l
	}
	l.refs++
	k.mu.Unlock()
	if !l.mu.TryLock() {
		if waiting != nil {
			waiting(key)
		}
		l.mu.Lock()
	}
	return func() {
		l.mu.Unlock()
		k.mu.Lock()
		l.refs--
		if l.refs == zero {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
}

// holdDocs marks documents a job reads, until releaseDocs.
func (s *Server) holdDocs(ids []string) {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	if s.held == nil {
		s.held = map[string]int{}
	}
	for _, id := range ids {
		s.held[id]++
	}
}

func (s *Server) releaseDocs(ids []string) {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	for _, id := range ids {
		if s.held[id]--; s.held[id] <= zero {
			delete(s.held, id)
		}
	}
}

func (s *Server) docHeld(id string) bool {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	return s.held[id] > zero
}
