package server

import (
	"net/http"

	"github.com/CharitonMedia/togavsu-pdf/internal/modkit"
)

// engineProxy forwards the app's engine calls (Stirling's /api/v1/* and RaioPDF's
// /local/*) to raio-serverd after checking the viewer. The viewer's context token,
// cookies and credentials never reach the engine; raio-serverd's own token is added
// on the loopback side only.
func (s *Server) engineProxy(w http.ResponseWriter, r *http.Request, v viewer) {
	r.Header.Del(modkit.ContextHeader)
	r.Header.Del("Cookie")
	r.Header.Del("Authorization")
	r.Header.Del("X-Csrf-Token")
	q := r.URL.Query()
	q.Del("context")
	r.URL.RawQuery = q.Encode()
	// The engine starts on its first call, so the firm's heap and idle limits must be
	// in place before one reaches it.
	s.ensureLimits(r.Context())
	s.c.Serverd.Proxy(w, r, r.PathValue("rest"))
}
