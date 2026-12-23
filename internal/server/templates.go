package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
)

// Court templates: formbook's courts and document types, rendered with Typst in
// raio-serverd. The module passes the list through and turns a render into an unsaved
// document.

func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request, v viewer) {
	var out json.RawMessage
	if err := s.c.Serverd.Call(r.Context(), http.MethodGet, "/templates", nil, &out); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type renderInput struct {
	Court    string         `json:"court"`
	Doctype  string         `json:"doctype"`
	Part     string         `json:"part"`
	Fields   map[string]any `json:"fields"`
	MatterID string         `json:"matter_id"`
}

// renderTemplate renders a caption or cover page and answers the new unsaved document.
func (s *Server) renderTemplate(w http.ResponseWriter, r *http.Request, v viewer) {
	var in renderInput
	if err := readJSON(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderTemplateWith(w, r, v, in)
}

// renderTemplateWith renders a decoded request (the agent API's render_template op
// comes here too).
func (s *Server) renderTemplateWith(w http.ResponseWriter, r *http.Request, v viewer, in renderInput) {
	ctx := r.Context()
	if in.Court == "" || in.Doctype == "" {
		s.fail(w, r, invalid("Pick the court and the document type."))
		return
	}
	if in.Part != "caption" && in.Part != "cover" {
		s.fail(w, r, invalid("The part is caption or cover."))
		return
	}
	in.MatterID = strings.TrimSpace(in.MatterID)
	if in.MatterID != "" {
		if _, err := s.getMatter(ctx, v.Token, in.MatterID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if in.Fields == nil {
		in.Fields = map[string]any{}
	}
	id := s.newID()
	dir := filepath.Join(s.c.WorkRoot, tmpDir, id)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		s.fail(w, r, err)
		return
	}
	defer os.RemoveAll(dir)
	res, err := s.c.Serverd.Run(ctx, "/ops/render_template", id, map[string]any{"court": in.Court, "doctype": in.Doctype,
		"part": in.Part, "fields": in.Fields, "output_dir": dir}, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var out struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(res, &out); err != nil || !inside(dir, out.Path) {
		s.fail(w, r, &serverd.OpError{Code: "OP_FAILED", Message: "The template didn't render a PDF."})
		return
	}
	name := cleanName(in.Doctype+" "+in.Part, "template.pdf")
	d, err := s.newDoc(ctx, docRow{UserID: v.UserID, Name: name, Origin: "output",
		MatterID: sql.NullString{String: in.MatterID, Valid: in.MatterID != ""}}, out.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, d.view())
}
