package server

import (
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	pdf "github.com/CharitonMedia/togavsu-pdf"
)

func versionString() string { return pdf.Version }

// The built RaioPDF app, served from UIDir at /app/. The entry page answers only a firm
// viewer's context token (it is opened as /m/pdf/app/?context=...); the scripts, styles,
// fonts and pdf.js assets beside it are the same public code for everyone, so the browser
// loads them without a token.

// appIndex serves the app's entry page.
func (s *Server) appIndex(w http.ResponseWriter, r *http.Request, v viewer) {
	b, err := os.ReadFile(filepath.Join(s.c.UIDir, "index.html"))
	if err != nil {
		s.fail(w, r, &apiError{Status: http.StatusServiceUnavailable, Code: "UNAVAILABLE", Msg: "The PDF app isn't installed in this image."})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

// appAsset serves one file of the built app. A path with no file extension is the
// app's own route and gets the entry page.
func (s *Server) appAsset(w http.ResponseWriter, r *http.Request) {
	rel := path.Clean("/" + r.PathValue("path"))
	if rel == "/" || path.Ext(rel) == "" {
		s.guard(false, s.appIndex)(w, r)
		return
	}
	full := filepath.Join(s.c.UIDir, filepath.FromSlash(strings.TrimPrefix(rel, "/")))
	if !strings.HasPrefix(full, filepath.Clean(s.c.UIDir)+string(filepath.Separator)) || filepath.Base(full) == "index.html" {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	if ct := mime.TypeByExtension(path.Ext(rel)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	switch path.Ext(rel) {
	case ".mjs", ".js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case ".wasm":
		w.Header().Set("Content-Type", "application/wasm")
	case ".bcmap":
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	http.ServeContent(w, r, "", info.ModTime(), f)
}
