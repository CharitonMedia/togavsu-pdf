package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCoreRateLimitResponse(t *testing.T) {
	upstream := httptest.NewRecorder()
	upstream.Header().Set("Retry-After", "2")
	upstream.WriteHeader(http.StatusTooManyRequests)
	upstream.WriteString(`{"code":"rate_limited","message":"rate limit exceeded"}`)
	err := readProblem(upstream.Result(), "/api/v1/files")
	w := httptest.NewRecorder()
	bareServer(t).fail(w, httptest.NewRequest(http.MethodGet, "/api/documents", nil), err)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "2" || !strings.Contains(w.Body.String(), "RATE_LIMITED") {
		t.Fatalf("unexpected rate-limit answer %d %s", w.Code, w.Body.String())
	}
}
