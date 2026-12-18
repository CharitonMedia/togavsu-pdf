package serverd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
)

// The test binary stands in for raio-serverd when started with this variable set: it
// follows docs/contracts/serverd.md (token, port line, NDJSON, exit when stdin closes),
// so the supervisor runs a real child process.
const fakeEnv = "CLAUDE_PDF_FAKE_SERVERD"

func TestMain(m *testing.M) {
	if os.Getenv(fakeEnv) == "1" {
		fakeServerd()
		return
	}
	os.Exit(m.Run())
}

func fakeServerd() {
	token := os.Getenv("RAIO_SERVERD_TOKEN")
	root := os.Getenv("RAIO_SERVERD_WORK_ROOT")
	heap := os.Getenv("RAIO_ENGINE_MAX_HEAP_MB")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(2)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "engine": map[string]bool{"running": false},
			"tools": map[string]string{"qpdf": "12", "work_root": root, "heap": heap, "pid": fmt.Sprint(os.Getpid())}})
	})
	mux.HandleFunc("POST /exit", func(http.ResponseWriter, *http.Request) { os.Exit(3) })
	mux.HandleFunc("POST /ops/{op}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			JobID string         `json:"job_id"`
			Args  map[string]any `json:"args"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc := json.NewEncoder(w)
		if r.PathValue("op") == "fail" {
			_ = enc.Encode(map[string]any{"error": map[string]string{"code": "VERIFICATION_FAILED", "message": "text left on page 2"}})
			return
		}
		_ = enc.Encode(map[string]any{"progress": map[string]int{"page": 1, "total": 2}})
		_ = enc.Encode(map[string]any{"progress": map[string]int{"page": 2, "total": 2}})
		_ = enc.Encode(map[string]any{"result": map[string]any{"job": body.JobID, "args": body.Args}})
	})
	mux.HandleFunc("POST /ops-empty", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "{\"progress\":{}}\n")
	})
	mux.HandleFunc("/engine/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"rest": r.PathValue("rest"), "method": r.Method})
	})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(TokenHeader) != token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"UNAUTHORIZED","message":"no"}}`)
			return
		}
		mux.ServeHTTP(w, r)
	})
	go func() { _ = http.Serve(ln, h) }()
	fmt.Printf("{\"port\": %d}\n", ln.Addr().(*net.TCPAddr).Port)
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func start(t *testing.T) *Supervisor {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeEnv, "1")
	s := Start(Options{Binary: exe, WorkRoot: t.TempDir(), PayloadDir: t.TempDir(),
		Limits: map[string]string{"RAIO_ENGINE_MAX_HEAP_MB": "2048"}, Log: log.New(io.Discard, "", 0)})
	t.Cleanup(s.Stop)
	return s
}

func TestSupervisorStartsWithTheContractEnvironment(t *testing.T) {
	s := start(t)
	h, err := s.Client().Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !h.OK || h.Tools["heap"] != "2048" || h.Tools["work_root"] == "" {
		t.Fatalf("health: %+v", h)
	}
}

func TestTokenIsRequired(t *testing.T) {
	s := start(t)
	base, _, err := s.Endpoint(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wrong := &Client{Endpoint: func(context.Context) (string, string, error) { return base, strings.Repeat("0", 64), nil }}
	_, err = wrong.Health(context.Background())
	var oe *OpError
	if !errors.As(err, &oe) || oe.Status != http.StatusUnauthorized {
		t.Fatalf("a wrong token: %v", err)
	}
}

func TestRestartsAfterExit(t *testing.T) {
	s := start(t)
	c := s.Client()
	first, err := c.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Call(context.Background(), http.MethodPost, "/exit", map[string]any{}, nil)
	for {
		h, err := c.Health(context.Background())
		if err == nil && h.Tools["pid"] != first.Tools["pid"] {
			break
		}
	}
	if s.Starts() < 2 {
		t.Fatalf("started %d times", s.Starts())
	}
}

func TestStopEndsTheProcess(t *testing.T) {
	s := start(t)
	if _, err := s.Client().Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.Stop()
	if _, _, err := s.Endpoint(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("after stop: %v", err)
	}
	if s.Starts() != 1 {
		t.Fatalf("started %d times; stop must not restart", s.Starts())
	}
}

func TestRunStreamsProgressAndResult(t *testing.T) {
	s := start(t)
	var mu sync.Mutex
	var progress []string
	res, err := s.Client().Run(context.Background(), "/ops/ocr", "job-1", map[string]any{"grant": "/w/x.pdf"}, func(p json.RawMessage) {
		mu.Lock()
		progress = append(progress, string(p))
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(progress) != 2 || !strings.Contains(string(res), `"job":"job-1"`) || !strings.Contains(string(res), "/w/x.pdf") {
		t.Fatalf("progress %v result %s", progress, res)
	}
	_, err = s.Client().Run(context.Background(), "/ops/fail", "job-2", nil, nil)
	var oe *OpError
	if !errors.As(err, &oe) || oe.Code != "VERIFICATION_FAILED" {
		t.Fatalf("final error line: %v", err)
	}
	_, err = s.Client().Run(context.Background(), "/ops-empty", "job-3", nil, nil)
	if !errors.As(err, &oe) || oe.Code != "OP_FAILED" {
		t.Fatalf("a stream with no result: %v", err)
	}
}
