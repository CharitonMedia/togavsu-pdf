package server

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/CharitonMedia/togavsu-pdf/internal/modkit"
	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
)

// Host commands: what the RaioPDF app calls through its togavsu host
// (docs/contracts/host-api.md, Host commands). Each takes the Tauri command's own
// arguments with file grants replaced by workspace document ids, and answers what the
// Tauri command answers with output grants replaced by new unsaved document ids, except
// the builders' (production set, batch cleanup, filing packet, binder, split), whose
// outputs are published on the matter the call names. The work runs in raio-serverd
// (docs/contracts/serverd.md), on paths in the work folder only.

// pathOps are the Tauri path-op commands (path_op_<name>) the module runs as serverd ops.
var pathOps = map[string]bool{
	"page_count": true, "document_facts": true, "inspect_protection": true, "decrypt": true,
	"extract_pages": true, "merge": true, "insert_pages": true, "replace_page": true,
	"split_by_max_bytes": true, "repair": true, "linearize": true, "compress": true,
	"scrub_metadata": true, "bates_stamp": true, "page_numbers": true, "watermark": true,
	"sanitize": true, "normalize": true, "ocr": true, "redact_areas": true,
	"prepare_filing": true, "build_binder": true, "apply_edits": true,
}

// shortOps answer at once instead of running as a job.
var shortOps = map[string]string{
	"path_ops_status":            "status",
	"path_op_page_count":         "page_count",
	"path_op_document_facts":     "document_facts",
	"path_op_inspect_protection": "inspect_protection",
}

// builders publish their outputs on the matter the call names, with a ZIP of the package
// RaioPDF writes.
var builders = map[string]bool{"build_production_set": true, "batch_cleanup": true, "build_filing_packet": true}

// publishedPathOps are the path ops that are builders too (PRD section 4: binders and
// split parts): their outputs are published on the matter the call names, not left as
// unsaved documents. RaioPDF writes no package for them, so there is no ZIP.
var publishedPathOps = map[string]bool{"build_binder": true, "split_by_max_bytes": true}

// progressEvent is the Tauri event a job's progress goes out as.
func progressEvent(op string) string {
	switch op {
	case "ocr":
		return "raiopdf-ocr-progress"
	case "protect":
		return "raiopdf-protect-progress"
	default:
		return "raiopdf-job-progress"
	}
}

// runHostCommand runs one host command.
func (s *Server) runHostCommand(w http.ResponseWriter, r *http.Request, v viewer) {
	cmd := r.PathValue("command")
	args := map[string]any{}
	if err := readJSON(r, &args); err != nil {
		s.fail(w, r, err)
		return
	}
	if _, ok := args[fieldFirmPack]; ok {
		s.fail(w, r, invalid("firmPack is set by the module and isn't accepted from callers."))
		return
	}
	ctx := r.Context()
	switch cmd {
	case "engine_start":
		s.engineStart(w, r)
		return
	case "engine_stop":
		writeJSON(w, http.StatusOK, nil)
		return
	case "path_op_cancel":
		if err := s.cancelJobByID(ctx, v, asString(args["jobToken"])); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, nil)
		return
	case "path_op_release_output":
		s.releaseOutput(w, r, v, asString(args["grant"]))
		return
	case "hash_file_for_grant":
		d, err := s.docFor(ctx, v, asString(args["grant"]))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"sha256": d.SHA256})
		return
	case "diagnostics_scrub_text":
		text, err := s.scrub(ctx, asString(args["text"]))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, text)
		return
	case "diagnostics_record_event":
		raw, _ := json.Marshal(args["event"])
		text, err := s.scrub(ctx, string(raw))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.diag.add(s.now(), text)
		writeJSON(w, http.StatusOK, nil)
		return
	}
	if op, ok := shortOps[cmd]; ok {
		s.shortOp(w, r, v, op, args)
		return
	}
	jobToken := asString(args["jobToken"])
	if jobToken != "" && !modkit.IsID(jobToken) {
		jobToken = ""
	}
	switch {
	case cmd == "protect_to_target":
		s.protectToTarget(w, r, v, jobToken, args)
	case builders[cmd]:
		s.builder(w, r, v, cmd, jobToken, args)
	case cmd == "read_production_continuation":
		s.productionContinuation(w, r, v, jobToken, args)
	case strings.HasPrefix(cmd, "path_op_") && publishedPathOps[strings.TrimPrefix(cmd, "path_op_")]:
		s.pathOpBuilder(w, r, v, strings.TrimPrefix(cmd, "path_op_"), jobToken, args)
	case strings.HasPrefix(cmd, "path_op_") && pathOps[strings.TrimPrefix(cmd, "path_op_")]:
		s.pathOpJob(w, r, v, strings.TrimPrefix(cmd, "path_op_"), jobToken, args)
	default:
		s.fail(w, r, &apiError{Status: http.StatusNotFound, Code: "UNAVAILABLE", Msg: "This command isn't available in Togavsu."})
	}
}

// engineStart answers what the Tauri engine_start answers, pointed at the engine proxy;
// the browser never sees raio-serverd's token.
func (s *Server) engineStart(w http.ResponseWriter, r *http.Request) {
	s.ensureLimits(r.Context())
	tool := map[string]any{"available": false, "missing": []string{"ocrmypdf", "tesseract"}}
	if h, err := s.c.Serverd.Health(r.Context()); err == nil {
		var missing []string
		for _, t := range []string{"ocrmypdf", "tesseract", "gs", "qpdf"} {
			if h.Tools[t] == "" {
				missing = append(missing, t)
			}
		}
		if missing == nil {
			missing = []string{}
		}
		tool = map[string]any{"available": len(missing) == zero, "missing": missing}
	}
	writeJSON(w, http.StatusOK, map[string]any{"baseUrl": prefix + "/api/engine", "authToken": "", "disabled": false, "ocrToolchain": tool})
}

func (s *Server) scrub(ctx context.Context, text string) (string, error) {
	res, err := s.c.Serverd.Run(ctx, "/ops/diagnostics_scrub_text", s.newID(), map[string]any{"text": text}, nil)
	if err != nil {
		return "", err
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return "", err
	}
	return out.Text, nil
}

// releaseOutput closes an output document the app no longer needs.
func (s *Server) releaseOutput(w http.ResponseWriter, r *http.Request, v viewer, id string) {
	ctx := r.Context()
	var origin string
	err := s.c.DB.QueryRowContext(ctx, `SELECT origin FROM workspace_documents WHERE id = $1 AND user_id = $2`, id, v.UserID).Scan(&origin)
	if errors.Is(err, sql.ErrNoRows) {
		s.fail(w, r, notFound())
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if origin == "output" {
		done, err := s.begin(ctx)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		defer done()
		if err := s.removeDoc(ctx, id); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, nil)
}

// sources are the documents a command's arguments named.
type sources struct {
	docs []docRow
}

func (src sources) matter() string {
	for _, d := range src.docs {
		if d.MatterID.Valid {
			return d.MatterID.String
		}
	}
	return ""
}

// ids are the documents' ids.
func (src sources) ids() []string {
	out := make([]string, zero, len(src.docs))
	for _, d := range src.docs {
		out = append(out, d.ID)
	}
	return out
}

func (src sources) attorneyOnly() bool {
	for _, d := range src.docs {
		if d.AttorneyOnly {
			return true
		}
	}
	return false
}

// idOf is the document id for a path that is one of the sources' working copies.
func (src sources) idOf(s *Server, path string) (string, bool) {
	clean := filepath.Clean(path)
	for _, d := range src.docs {
		if clean == s.docPath(d.ID) {
			return d.ID, true
		}
	}
	return "", false
}

func grantKey(k string) bool  { return k == "grant" || strings.HasSuffix(k, "Grant") }
func grantsKey(k string) bool { return k == "grants" || strings.HasSuffix(k, "Grants") }

// toPaths replaces every document id under a grant key with the document's path, after
// checking it is the viewer's and the viewer still reaches its file. It returns a new
// value and the documents named.
func (s *Server) toPaths(ctx context.Context, v viewer, in any) (any, sources, error) {
	var src sources
	seen := map[string]bool{}
	resolve := func(id string) (string, error) {
		d, err := s.docFor(ctx, v, id)
		if err != nil {
			return "", err
		}
		if !seen[d.ID] {
			seen[d.ID] = true
			src.docs = append(src.docs, d)
		}
		return s.docPath(d.ID), nil
	}
	var walk func(any) (any, error)
	walk = func(x any) (any, error) {
		switch t := x.(type) {
		case map[string]any:
			out := make(map[string]any, len(t))
			for k, val := range t {
				switch {
				case grantKey(k):
					if id, ok := val.(string); ok {
						p, err := resolve(id)
						if err != nil {
							return nil, err
						}
						out[k] = p
						continue
					}
				case grantsKey(k):
					if list, ok := val.([]any); ok {
						paths := make([]any, zero, len(list))
						for _, it := range list {
							id, ok := it.(string)
							if !ok {
								return nil, invalid("A list of documents holds something that isn't a document id.")
							}
							p, err := resolve(id)
							if err != nil {
								return nil, err
							}
							paths = append(paths, p)
						}
						out[k] = paths
						continue
					}
				}
				w, err := walk(val)
				if err != nil {
					return nil, err
				}
				out[k] = w
			}
			return out, nil
		case []any:
			out := make([]any, zero, len(t))
			for _, it := range t {
				w, err := walk(it)
				if err != nil {
					return nil, err
				}
				out = append(out, w)
			}
			return out, nil
		default:
			return x, nil
		}
	}
	out, err := walk(in)
	return out, src, err
}

// inside reports whether path is dir or inside it, after symlinks.
func inside(dir, path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(base, real)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// mapStrings walks a result and replaces every string f maps; f answers (replacement,
// rename key to, true) for a string it takes.
func mapStrings(x any, f func(key, s string) (any, string, bool, error)) (any, error) {
	switch t := x.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		keys := make([]string, zero, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			val := t[k]
			if str, ok := val.(string); ok {
				rep, rename, took, err := f(k, str)
				if err != nil {
					return nil, err
				}
				if took {
					if rename != "" {
						out[rename] = rep
					} else {
						out[k] = rep
					}
					continue
				}
			}
			w, err := mapStrings(val, f)
			if err != nil {
				return nil, err
			}
			out[k] = w
		}
		return out, nil
	case []any:
		out := make([]any, zero, len(t))
		for _, it := range t {
			if str, ok := it.(string); ok {
				rep, _, took, err := f("", str)
				if err != nil {
					return nil, err
				}
				if took {
					out = append(out, rep)
					continue
				}
			}
			w, err := mapStrings(it, f)
			if err != nil {
				return nil, err
			}
			out = append(out, w)
		}
		return out, nil
	default:
		return x, nil
	}
}

// outputsToDocs turns every output path in a path op's result into a new unsaved
// document; a "path" key becomes grantName ("outputGrant", or "fileGrant").
func (s *Server) outputsToDocs(ctx context.Context, v viewer, j *job, src sources, res json.RawMessage, grantName string) (any, error) {
	var x any
	if err := json.Unmarshal(res, &x); err != nil {
		return nil, err
	}
	out := s.jobOut(j.ID)
	matter := src.matter()
	return mapStrings(x, func(key, str string) (any, string, bool, error) {
		if !filepath.IsAbs(str) || !strings.HasPrefix(str, s.c.WorkRoot) {
			return nil, "", false, nil
		}
		if id, ok := src.idOf(s, str); ok {
			return id, "", true, nil
		}
		if !inside(out, str) {
			return nil, "", true, nil
		}
		info, err := os.Stat(str)
		if err != nil || !info.Mode().IsRegular() {
			return nil, "", false, nil
		}
		d := docRow{UserID: v.UserID, Name: cleanName(filepath.Base(str), "output.pdf"), AttorneyOnly: src.attorneyOnly(), Origin: "output",
			MatterID: sql.NullString{String: matter, Valid: matter != ""}}
		d, err = s.newDoc(ctx, d, str)
		if err != nil {
			return nil, "", false, err
		}
		rename := ""
		if key == "path" {
			rename = grantName
		}
		return d.ID, rename, true, nil
	})
}

// shortOp runs a quick path op and answers its result at once.
func (s *Server) shortOp(w http.ResponseWriter, r *http.Request, v viewer, op string, args map[string]any) {
	ctx := r.Context()
	in, _, err := s.toPaths(ctx, v, args)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.c.Serverd.Run(ctx, "/ops/"+op, s.newID(), in, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res)
}

// pathOpJob runs a path op as a job. Its outputs become unsaved documents on the source
// document's matter, attorney-only when a source was.
func (s *Server) pathOpJob(w http.ResponseWriter, r *http.Request, v viewer, op, jobToken string, args map[string]any) {
	in, src, err := s.toPaths(r.Context(), v, args)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.startJob(w, r, v, jobToken, "host", "path_op_"+op, progressEvent(op), src.matter(), src.ids(), func(ctx context.Context, j *job) (any, error) {
		m := in.(map[string]any)
		m["output_dir"] = s.jobOut(j.ID)
		if _, ok := m["jobToken"]; ok {
			m["jobToken"] = j.ID
		}
		if err := os.MkdirAll(s.jobOut(j.ID), dirMode); err != nil {
			return nil, err
		}
		s.pushFirmLimits(ctx)
		res, err := s.runJobCall(ctx, j, "/ops/"+op, m)
		if err != nil {
			return nil, err
		}
		return s.outputsToDocs(ctx, v, j, src, res, "outputGrant")
	})
}

// outputMatter reads a builder's outputDir {"matter_id"} (or output_dir) and checks the
// viewer can see the matter.
func (s *Server) outputMatter(ctx context.Context, v viewer, args map[string]any) (string, error) {
	matterID, _ := target(args["outputDir"])
	if matterID == "" {
		matterID, _ = target(args["output_dir"])
	}
	if matterID == "" {
		return "", invalid("Pick the matter for the outputs (outputDir.matter_id).")
	}
	if _, err := s.getMatter(ctx, v.Token, matterID); err != nil {
		return "", err
	}
	delete(args, "outputDir")
	delete(args, "output_dir")
	return matterID, nil
}

// pathOpBuilder runs a binder or a split as a job and publishes every output on the matter
// the call names before the job reports success. Outputs follow the sources'
// attorney-only flag.
func (s *Server) pathOpBuilder(w http.ResponseWriter, r *http.Request, v viewer, op, jobToken string, args map[string]any) {
	ctx := r.Context()
	matterID, err := s.outputMatter(ctx, v, args)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in, src, err := s.toPaths(ctx, v, args)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.startJob(w, r, v, jobToken, "host", "path_op_"+op, progressEvent(op), matterID, src.ids(), func(ctx context.Context, j *job) (any, error) {
		m := in.(map[string]any)
		m["output_dir"] = s.jobOut(j.ID)
		if _, ok := m["jobToken"]; ok {
			m["jobToken"] = j.ID
		}
		if err := os.MkdirAll(s.jobOut(j.ID), dirMode); err != nil {
			return nil, err
		}
		s.pushFirmLimits(ctx)
		res, err := s.runJobCall(ctx, j, "/ops/"+op, m)
		if err != nil {
			return nil, err
		}
		return s.publishPathOutputs(ctx, v, j, src, matterID, res)
	})
}

// publishPathOutputs publishes each output a path op's result names, in the order it
// names them, and answers the result with each output's "path" replaced by "outputGrant"
// (the published file's document id) and "output" ({document_id, file_id, name}), plus
// "published", every output. A source's path goes back as its document id. An output
// that isn't there, or a publish that fails, fails the job.
func (s *Server) publishPathOutputs(ctx context.Context, v viewer, j *job, src sources, matterID string, res json.RawMessage) (any, error) {
	var x any
	if err := json.Unmarshal(res, &x); err != nil {
		return nil, err
	}
	out := s.jobOut(j.ID)
	attorneyOnly := src.attorneyOnly()
	byPath := map[string]published{}
	var list []published
	publish := func(p string) (published, error) {
		clean := filepath.Clean(p)
		if pub, ok := byPath[clean]; ok {
			return pub, nil
		}
		info, err := os.Lstat(clean)
		if err != nil || !info.Mode().IsRegular() || !inside(out, clean) {
			return published{}, &serverd.OpError{Code: "OP_FAILED", Message: "An output wasn't written."}
		}
		name := filepath.Base(clean)
		f, err := s.publishOutput(ctx, v, matterID, name, clean, attorneyOnly)
		if err != nil {
			return published{}, err
		}
		pub := published{FileID: f.ID, Name: name}
		if strings.HasSuffix(strings.ToLower(name), ".pdf") {
			d, err := s.newDoc(ctx, docRow{UserID: v.UserID, Name: name, AttorneyOnly: attorneyOnly, Origin: "file",
				MatterID: sql.NullString{String: matterID, Valid: true}, FileID: sql.NullString{String: f.ID, Valid: true},
				VersionID: sql.NullString{String: deref(f.CurrentVersionID), Valid: f.CurrentVersionID != nil}}, clean)
			if err != nil {
				return published{}, err
			}
			id := d.ID
			pub.DocumentID = &id
		}
		byPath[clean] = pub
		list = append(list, pub)
		return pub, nil
	}
	ours := func(str string) bool {
		return filepath.IsAbs(str) && strings.HasPrefix(filepath.Clean(str), filepath.Clean(s.c.WorkRoot)+string(filepath.Separator))
	}
	var walk func(any) (any, error)
	walk = func(x any) (any, error) {
		switch t := x.(type) {
		case map[string]any:
			// An output object's own path first, so outputs publish in the order the
			// result lists them.
			keys := make([]string, zero, len(t))
			for k := range t {
				if k != "path" {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			if _, ok := t["path"]; ok {
				keys = append([]string{"path"}, keys...)
			}
			outMap := make(map[string]any, len(t)+one)
			for _, k := range keys {
				val := t[k]
				if str, isStr := val.(string); isStr && ours(str) {
					if id, ok := src.idOf(s, str); ok {
						outMap[k] = id
						continue
					}
					pub, err := publish(str)
					if err != nil {
						return nil, err
					}
					if k != "path" {
						outMap[k] = pub
						continue
					}
					var grant any
					if pub.DocumentID != nil {
						grant = *pub.DocumentID
					}
					outMap["outputGrant"], outMap["output"] = grant, pub
					continue
				}
				if _, set := outMap[k]; set {
					continue // outputGrant from the output's path wins
				}
				w, err := walk(val)
				if err != nil {
					return nil, err
				}
				outMap[k] = w
			}
			return outMap, nil
		case []any:
			outList := make([]any, zero, len(t))
			for _, it := range t {
				w, err := walk(it)
				if err != nil {
					return nil, err
				}
				outList = append(outList, w)
			}
			return outList, nil
		default:
			return x, nil
		}
	}
	mapped, err := walk(x)
	if err != nil {
		return nil, err
	}
	if list == nil {
		return nil, &serverd.OpError{Code: "OP_FAILED", Message: "The operation reported no output."}
	}
	m, ok := mapped.(map[string]any)
	if !ok {
		return map[string]any{"result": mapped, "published": list}, nil
	}
	m["published"] = list
	return m, nil
}

// target reads a {"matter_id", "name"} output target.
func target(x any) (matterID, name string) {
	m, _ := x.(map[string]any)
	return strings.TrimSpace(asString(m["matter_id"])), strings.TrimSpace(asString(m["name"]))
}

// protectToTarget makes the AES-256 protected copy and publishes it as a new file on the
// matter and under the name the viewer picked. The password travels only in this
// request's body and the job's memory: never in a log, a record or a file.
func (s *Server) protectToTarget(w http.ResponseWriter, r *http.Request, v viewer, jobToken string, args map[string]any) {
	ctx := r.Context()
	matterID, name := target(args["target"])
	if matterID == "" {
		s.fail(w, r, invalid("Pick the matter for the protected copy (target.matter_id)."))
		return
	}
	if _, err := s.getMatter(ctx, v.Token, matterID); err != nil {
		s.fail(w, r, err)
		return
	}
	delete(args, "target")
	in, src, err := s.toPaths(ctx, v, args)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(src.docs) == zero {
		s.fail(w, r, invalid("Name the document to protect (grant)."))
		return
	}
	name = cleanName(name, strings.TrimSuffix(src.docs[zero].Name, ".pdf")+" (protected).pdf")
	s.startJob(w, r, v, jobToken, "host", "protect_to_target", progressEvent("protect"), matterID, src.ids(), func(ctx context.Context, j *job) (any, error) {
		m := in.(map[string]any)
		m["output_dir"] = s.jobOut(j.ID)
		if err := os.MkdirAll(s.jobOut(j.ID), dirMode); err != nil {
			return nil, err
		}
		res, err := s.runJobCall(ctx, j, "/ops/protect", m)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		if err := json.Unmarshal(res, &out); err != nil {
			return nil, err
		}
		p := asString(out["path"])
		if !inside(s.jobOut(j.ID), p) {
			return nil, &serverd.OpError{Code: "OP_FAILED", Message: "The protected copy wasn't written."}
		}
		f, err := s.publishOutput(ctx, v, matterID, name, p, src.attorneyOnly())
		if err != nil {
			return nil, err
		}
		d := docRow{UserID: v.UserID, Name: name, AttorneyOnly: src.attorneyOnly(), Origin: "file",
			MatterID: sql.NullString{String: matterID, Valid: true}, FileID: sql.NullString{String: f.ID, Valid: true},
			VersionID: sql.NullString{String: deref(f.CurrentVersionID), Valid: f.CurrentVersionID != nil}}
		d, err = s.newDoc(ctx, d, p)
		if err != nil {
			return nil, err
		}
		delete(out, "path")
		out["fileGrant"] = d.ID
		out["file_id"] = f.ID
		out["name"] = name
		return out, nil
	})
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// publishOutput publishes one output as the viewer. Attorney-only means firm only, so
// admins, attorneys and staff publish attorney-only outputs the same.
func (s *Server) publishOutput(ctx context.Context, v viewer, matterID, name, path string, attorneyOnly bool) (coreFile, error) {
	return s.publishFile(ctx, v.Token, matterID, name, path, attorneyOnly)
}

// builder runs a production set, batch cleanup or filing packet and publishes every
// output on the matter the call names: each file in the package, then one ZIP of the
// whole package as RaioPDF laid it out. Production set outputs are attorney-only while
// production_attorney_only is on; other outputs follow the sources' attorney-only flag.
func (s *Server) builder(w http.ResponseWriter, r *http.Request, v viewer, cmd, jobToken string, args map[string]any) {
	ctx := r.Context()
	matterID, err := s.outputMatter(ctx, v, args)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var prior *coreFile
	if cmd == "build_production_set" {
		if prior, err = s.continuation(ctx, v, args); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if args[fieldFirmPack] == nil {
		switch cmd {
		case "build_filing_packet":
			err = s.checkPack(ctx, v.Token, args, fieldPack, true)
		case "batch_cleanup":
			err = s.checkPack(ctx, v.Token, args, fieldPackID, false)
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	in, src, err := s.toPaths(ctx, v, args)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	attorneyOnly := src.attorneyOnly()
	if cmd == "build_production_set" && s.boolSetting(s.settings(ctx), "production_attorney_only") {
		attorneyOnly = true
	}
	s.startJob(w, r, v, jobToken, "host", cmd, progressEvent(cmd), matterID, src.ids(), func(ctx context.Context, j *job) (any, error) {
		out := s.jobOut(j.ID)
		if err := os.MkdirAll(out, dirMode); err != nil {
			return nil, err
		}
		m := in.(map[string]any)
		m["output_dir"] = out
		if prior != nil {
			root, err := s.fetchPackage(ctx, v, j, *prior)
			if err != nil {
				return nil, err
			}
			m["continueFrom"] = root
		}
		s.pushFirmLimits(ctx)
		res, err := s.runJobCall(ctx, j, "/ops/"+cmd, m)
		if err != nil {
			return nil, err
		}
		return s.publishPackage(ctx, v, j, src, matterID, attorneyOnly, res)
	})
}

// published is one output as a builder's result lists it.
type published struct {
	DocumentID *string `json:"document_id"`
	FileID     string  `json:"file_id"`
	Name       string  `json:"name"`
}

func (s *Server) publishPackage(ctx context.Context, v viewer, j *job, src sources, matterID string, attorneyOnly bool, res json.RawMessage) (any, error) {
	out := s.jobOut(j.ID)
	var files []string
	err := filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	// The ZIP first, while the package is still laid out on disk.
	zipPath := filepath.Join(s.jobDir(j.ID), "package.zip")
	if err := zipDir(out, zipPath); err != nil {
		return nil, err
	}
	byPath := map[string]published{}
	for _, p := range files {
		name := filepath.Base(p)
		f, err := s.publishOutput(ctx, v, matterID, name, p, attorneyOnly)
		if err != nil {
			return nil, err
		}
		pub := published{FileID: f.ID, Name: name}
		if strings.HasSuffix(strings.ToLower(name), ".pdf") {
			d, err := s.newDoc(ctx, docRow{UserID: v.UserID, Name: name, AttorneyOnly: attorneyOnly, Origin: "file",
				MatterID: sql.NullString{String: matterID, Valid: true}, FileID: sql.NullString{String: f.ID, Valid: true},
				VersionID: sql.NullString{String: deref(f.CurrentVersionID), Valid: f.CurrentVersionID != nil}}, p)
			if err != nil {
				return nil, err
			}
			id := d.ID
			pub.DocumentID = &id
		}
		byPath[p] = pub
	}
	var x any
	if err := json.Unmarshal(res, &x); err != nil {
		return nil, err
	}
	x = absPackagePaths(x, packageRootIn(x, out))
	var zipPub *published
	mapped, err := mapStrings(x, func(_, str string) (any, string, bool, error) {
		if !filepath.IsAbs(str) || !strings.HasPrefix(str, s.c.WorkRoot) {
			return nil, "", false, nil
		}
		clean := filepath.Clean(str)
		if pub, ok := byPath[clean]; ok {
			return pub, "", true, nil
		}
		if clean == filepath.Clean(out) || strings.HasPrefix(clean, filepath.Clean(out)+string(filepath.Separator)) {
			// A folder of the package: the package ZIP stands for it.
			if zipPub == nil {
				name := "package.zip"
				if base := filepath.Base(clean); clean != filepath.Clean(out) {
					name = base + ".zip"
				}
				f, err := s.publishOutput(ctx, v, matterID, name, zipPath, attorneyOnly)
				if err != nil {
					return nil, "", false, err
				}
				zipPub = &published{FileID: f.ID, Name: name}
			}
			return *zipPub, "", true, nil
		}
		if id, ok := src.idOf(s, str); ok {
			return id, "", true, nil
		}
		return nil, "", true, nil
	})
	if err != nil {
		return nil, err
	}
	if zipPub == nil {
		f, err := s.publishOutput(ctx, v, matterID, "package.zip", zipPath, attorneyOnly)
		if err != nil {
			return nil, err
		}
		zipPub = &published{FileID: f.ID, Name: "package.zip"}
	}
	list := make([]published, zero, len(files))
	for _, p := range files {
		list = append(list, byPath[p])
	}
	if m, ok := mapped.(map[string]any); ok {
		m["published"] = list
		m["package_zip"] = zipPub
		return m, nil
	}
	return map[string]any{"result": mapped, "published": list, "package_zip": zipPub}, nil
}

// packageRelFields are the result fields in which RaioPDF's package builders
// (production-set, batch-cleanup and filing-packet, through the MCP tools and the shell
// commands alike) name a file by its path relative to the package root: outputs (also
// each files[].outputs of a batch cleanup), the index, load file, privilege log,
// manifest, packet and report files, and the combined PDF.
var packageRelFields = map[string]bool{
	"outputs": true, "indexPdf": true, "indexCsv": true, "indexLocation": true, "combinedPdf": true,
	"loadFileDat": true, "privilegeLogLocation": true, "manifestPdf": true, "packetJson": true,
	"reportPdf": true, "reportJson": true,
}

// packageRootIn is the package root a builder's result names (packageRoot, an absolute
// path RaioPDF resolves from the output folder), when it lies inside dir; otherwise dir.
func packageRootIn(x any, dir string) string {
	dir = filepath.Clean(dir)
	m, _ := x.(map[string]any)
	root, _ := m["packageRoot"].(string)
	if root == "" || !filepath.IsAbs(root) {
		return dir
	}
	root = filepath.Clean(root)
	if root == dir || strings.HasPrefix(root, dir+string(filepath.Separator)) {
		return root
	}
	return dir
}

// absPackagePaths returns a builder's result with every package-relative path under a
// packageRelFields key made absolute under root, so the outputs map to the files
// published from the package. A value that is absolute, empty or would leave the
// package stays as it is.
func absPackagePaths(x any, root string) any {
	abs := func(v any) any {
		str, ok := v.(string)
		if !ok || str == "" || filepath.IsAbs(str) {
			return v
		}
		rel := filepath.FromSlash(str)
		if !filepath.IsLocal(rel) {
			return v
		}
		return filepath.Join(root, rel)
	}
	switch t := x.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if packageRelFields[k] {
				switch vt := val.(type) {
				case string:
					out[k] = abs(vt)
					continue
				case []any:
					list := make([]any, zero, len(vt))
					for _, it := range vt {
						if _, isStr := it.(string); isStr {
							list = append(list, abs(it))
						} else {
							list = append(list, absPackagePaths(it, root))
						}
					}
					out[k] = list
					continue
				}
			}
			out[k] = absPackagePaths(val, root)
		}
		return out
	case []any:
		out := make([]any, zero, len(t))
		for _, it := range t {
			out = append(out, absPackagePaths(it, root))
		}
		return out
	default:
		return x
	}
}

// zipDir writes every file under dir into a ZIP at dst, with paths relative to dir.
func zipDir(dir, dst string) error {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fileMode)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		hdr := &zip.FileHeader{Name: filepath.ToSlash(rel), Method: zip.Deflate}
		hdr.Modified = time.Unix(zero64, zero64).UTC()
		dst, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, src)
		src.Close()
		return err
	})
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// productionContinuation reads a previous production's package (its ZIP, or its
// manifest) so the next set continues its Bates numbers.
func (s *Server) productionContinuation(w http.ResponseWriter, r *http.Request, v viewer, jobToken string, args map[string]any) {
	ctx := r.Context()
	fileID := strings.TrimSpace(asString(args["file_id"]))
	if fileID == "" {
		s.fail(w, r, invalid("Name the previous package's ZIP or manifest (file_id)."))
		return
	}
	f, err := s.getFile(ctx, v.Token, fileID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.startJob(w, r, v, jobToken, "host", "read_production_continuation", progressEvent(""), f.matter(), nil, func(ctx context.Context, j *job) (any, error) {
		root, err := s.fetchPackage(ctx, v, j, f)
		if err != nil {
			return nil, err
		}
		res, err := s.runJobCall(ctx, j, "/ops/read_production_continuation", map[string]any{"directoryGrant": root})
		if err != nil {
			return nil, err
		}
		return res, nil
	})
}

// fetchPackage downloads a previous production package's ZIP (or its manifest) into the
// job's folder as the viewer and answers the package folder, the one that holds
// raio-manifest/.
func (s *Server) fetchPackage(ctx context.Context, v viewer, j *job, f coreFile) (string, error) {
	ver, err := s.fileVersion(ctx, v.Token, f, "")
	if err != nil {
		return "", err
	}
	dl := filepath.Join(s.jobDir(j.ID), "download")
	if _, _, err := s.downloadVersion(ctx, v.Token, f.ID, ver.ID, dl, s.maxInput(s.settings(ctx))); err != nil {
		return "", err
	}
	pkg := filepath.Join(s.jobDir(j.ID), "package")
	if strings.HasSuffix(strings.ToLower(f.Name), ".zip") {
		if err := unzipInto(dl, pkg, s.maxInput(s.settings(ctx))); err != nil {
			return "", err
		}
	} else {
		if err := os.MkdirAll(filepath.Join(pkg, "raio-manifest"), dirMode); err != nil {
			return "", err
		}
		if err := os.Rename(dl, filepath.Join(pkg, "raio-manifest", "manifest.json")); err != nil {
			return "", err
		}
	}
	return packageRoot(pkg), nil
}

// continuation reads a production set's continueFrom {"file_id"} (the prior package's
// ZIP or manifest on a matter), checks the viewer reaches that file, and takes it out of
// the arguments; the job downloads it and passes its package folder on. A null or
// missing continueFrom is no continuation.
func (s *Server) continuation(ctx context.Context, v viewer, args map[string]any) (*coreFile, error) {
	raw, ok := args["continueFrom"]
	if !ok || raw == nil {
		delete(args, "continueFrom")
		return nil, nil
	}
	m, isObject := raw.(map[string]any)
	fileID := strings.TrimSpace(asString(m["file_id"]))
	if !isObject || fileID == "" {
		return nil, invalid("Name the previous package's ZIP or manifest (continueFrom.file_id).")
	}
	f, err := s.getFile(ctx, v.Token, fileID)
	if err != nil {
		return nil, err
	}
	if f.TrashedAt != nil {
		return nil, notFound()
	}
	delete(args, "continueFrom")
	return &f, nil
}

// packageRoot is the folder that holds raio-manifest/: the extracted folder itself, or
// its one package folder (the module's ZIP keeps the package's own folder name).
func packageRoot(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, "raio-manifest")); err == nil {
		return dir
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return dir
	}
	for _, e := range entries {
		if e.IsDir() {
			if _, err := os.Stat(filepath.Join(dir, e.Name(), "raio-manifest")); err == nil {
				return filepath.Join(dir, e.Name())
			}
		}
	}
	return dir
}

// unzipInto extracts a ZIP into dir, refusing any entry that would land outside it and
// any archive that unpacks to more than limit bytes.
func unzipInto(zipPath, dir string, limit int64) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return invalid("That file is not a ZIP of a production package.")
	}
	defer zr.Close()
	var total int64
	for _, f := range zr.File {
		name := filepath.FromSlash(f.Name)
		dst := filepath.Join(dir, name)
		if !strings.HasPrefix(dst, filepath.Clean(dir)+string(filepath.Separator)) {
			return invalid("The ZIP holds a path outside its own folder.")
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dst, dirMode); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), dirMode); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		n, _, err := writeLimited(dst, rc, limit-total)
		rc.Close()
		if err != nil {
			return err
		}
		total += n
	}
	return nil
}
