package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
)

// A raio-serverd the supervisor started again begins with the shipped defaults, so the
// firm's engine limits are sent to it again; the same process isn't configured twice.
func TestPushLimitsConfiguresARestartedServerd(t *testing.T) {
	var mu sync.Mutex
	configured := 0
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config" {
			mu.Lock()
			configured++
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer fake.Close()
	token := "first-process"
	client := &serverd.Client{Endpoint: func(context.Context) (string, string, error) {
		mu.Lock()
		defer mu.Unlock()
		return fake.URL, token, nil
	}}
	s, err := New(Config{Serverd: client, WorkRoot: t.TempDir(), NoBackground: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return configured
	}
	firm := map[string]string{"engine_max_heap_mb": "3072", "engine_idle_minutes": "5", "node_lane_max_mb": "200"}

	s.pushLimits(t.Context(), firm)
	s.pushLimits(t.Context(), firm)
	if n := count(); n != 1 {
		t.Fatalf("the same process was configured %d times, want 1", n)
	}
	mu.Lock()
	token = "second-process"
	mu.Unlock()
	s.pushLimits(t.Context(), firm)
	if n := count(); n != 2 {
		t.Fatalf("a restarted process was configured %d times in all, want 2", n)
	}
	s.pushLimits(t.Context(), firm)
	if n := count(); n != 2 {
		t.Fatalf("configured %d times, want 2", n)
	}
}

// The engine starts on its first call, so a process that doesn't have the firm's
// limits yet gets them before an engine call reaches it, and only then.
func TestEngineCallsReachAServerdThatHasTheFirmLimits(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer fake.Close()
	token := "first-process"
	client := &serverd.Client{Endpoint: func(context.Context) (string, string, error) {
		mu.Lock()
		defer mu.Unlock()
		return fake.URL, token, nil
	}}
	s, err := New(Config{Serverd: client, WorkRoot: t.TempDir(), NoBackground: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	proxy := func() {
		r := httptest.NewRequest(http.MethodGet, "/api/engine/api/v1/info/status", nil)
		r.SetPathValue("rest", "api/v1/info/status")
		w := httptest.NewRecorder()
		s.engineProxy(w, r, viewer{UserID: "user-1"})
		if w.Code != http.StatusOK {
			t.Fatalf("proxy: %d %s", w.Code, w.Body)
		}
	}
	seen := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), calls...)
	}

	proxy()
	proxy()
	if got := seen(); len(got) != 3 || got[0] != "/config" || got[1] != "/engine/api/v1/info/status" || got[2] != "/engine/api/v1/info/status" {
		t.Fatalf("calls %v, want /config once before the engine calls", got)
	}
	mu.Lock()
	token = "second-process"
	mu.Unlock()
	proxy()
	if got := seen(); len(got) != 5 || got[3] != "/config" || got[4] != "/engine/api/v1/info/status" {
		t.Fatalf("calls %v, want /config again for the new process", got)
	}
}
