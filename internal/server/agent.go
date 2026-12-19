package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
)

// The agent API's tool lane (PRD section 6, docs/contracts/host-api.md, Agent API): every
// RaioPDF MCP tool at POST /api/tools/{tool} with the tool's own input fields, except
// that the file fields (path, input, inputs, main, exhibits[].path, sources[].path,
// continueFrom) name a workspace document id or a core file id, and output and outputDir
// become matter_id plus an optional output_name. The tool runs in raio-serverd's one-shot
// lane on copies in the job's folder; every output is published as a core file on the
// matter the call names before the job succeeds, and the result keeps RaioPDF's fields
// with output paths replaced by the published core file ids. No path of the work folder
// reaches the caller.

// agentTool is one MCP tool as the agent API offers it.
type agentTool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description,omitempty"`
	Annotations map[string]any `json:"annotations,omitempty"`
	// Writes says what the tool makes: "file" (one PDF), "files" (several), "package" (a
	// package and its ZIP), or "" for a tool that only reads.
	Writes       string         `json:"writes"`
	InputSchema  map[string]any `json:"input_schema"`
	OutputSchema map[string]any `json:"output_schema,omitempty"`

	outputKey string // "output" or "outputDir"
}

// Fields of the MCP tools' inputs.
const (
	fieldMatter       = "matter_id"
	fieldOutputName   = "output_name"
	fieldContinueFrom = "continueFrom"
	fieldPack         = "pack"
	fieldPackID       = "packId"
)

// toolFileFields hold one input PDF; toolFileListFields hold a list of them. Inside
// sources[] and exhibits[] the field is "path".
var (
	toolFileFields     = map[string]bool{"path": true, "input": true, "main": true}
	toolFileListFields = map[string]bool{"inputs": true}
	// toolPathFields are the output and internal path fields an agent never sends.
	toolPathFields = map[string]bool{"output": true, "outputDir": true, "outputPath": true, "tempPath": true, "mainPath": true, "packageRoot": true}
	// packageTools write a package RaioPDF lays out on disk; the module publishes its
	// files and one ZIP of it.
	packageTools = map[string]bool{"build_production_set": true, "batch_cleanup": true, "build_filing_packet": true}
	// toolSuffix names a tool's output after its first source ("brief-ocr.pdf").
	toolSuffix = map[string]string{
		"ocr_pdf": "ocr", "merge_pdfs": "merged", "rotate_pages": "rotated", "compress_pdf": "compressed",
		"remove_encryption": "unlocked", "sanitize_pdf": "sanitized", "scrub_metadata": "scrubbed",
		"build_exhibit_binder": "binder", "bates_stamp": "bates", "page_numbers": "numbered", "extract_pages": "pages",
		"redact_terms": "redacted", "highlight_text": "highlighted", "underline_text": "underlined",
		"strikethrough_text": "struck", "add_comment": "commented", "split_pdf": "parts", "bates_stamp_folder": "bates",
		"build_production_set": "production", "batch_cleanup": "cleanup", "build_filing_packet": "filing-packet",
		"build_cover_page": "cover-page",
	}
)

// toolWording says what a tool's description says about paths in this API's terms.
var toolWording = strings.NewReplacer("in an absolute local PDF path", "in a PDF", "into an output directory", "and publishes them on the matter")

var (
	toolsOnce sync.Once
	toolsList []agentTool
	toolsByID map[string]*agentTool
	toolsErr  error
)

// agentTools reads the MCP tool listing the module ships (pdf.ToolListing) once and
// rewrites each input schema for the agent API.
func agentTools() ([]agentTool, map[string]*agentTool, error) {
	toolsOnce.Do(func() {
		var listing struct {
			Tools []struct {
				Name         string         `json:"name"`
				Title        string         `json:"title"`
				Description  string         `json:"description"`
				InputSchema  map[string]any `json:"inputSchema"`
				OutputSchema map[string]any `json:"outputSchema"`
				Annotations  map[string]any `json:"annotations"`
			} `json:"tools"`
		}
		if toolsErr = json.Unmarshal(pdf.ToolListing(), &listing); toolsErr != nil {
			return
		}
		toolsByID = map[string]*agentTool{}
		for _, t := range listing.Tools {
			at := agentTool{Name: t.Name, Title: t.Title, Description: toolWording.Replace(t.Description), Annotations: t.Annotations}
			props, _ := t.InputSchema["properties"].(map[string]any)
			switch {
			case props["outputDir"] != nil:
				at.outputKey, at.Writes = "outputDir", "files"
			case props["output"] != nil:
				at.outputKey, at.Writes = "output", "file"
			}
			if packageTools[t.Name] {
				at.Writes = "package"
			}
			at.InputSchema = agentInputSchema(t.InputSchema, at.Writes != "")
			at.OutputSchema = agentOutputSchema(t.OutputSchema, at.Writes != "")
			toolsList = append(toolsList, at)
		}
		sort.Slice(toolsList, func(i, j int) bool { return toolsList[i].Name < toolsList[j].Name })
		for i := range toolsList {
			toolsByID[toolsList[i].Name] = &toolsList[i]
		}
	})
	return toolsList, toolsByID, toolsErr
}

const fileRefDescription = "A PDF: the id of one of your open workspace documents, or a core file id you can open."

// agentInputSchema is a tool's MCP input schema with every file field described as a
// file reference, output and outputDir removed, and matter_id and output_name added
// for a tool that writes.
func agentInputSchema(in map[string]any, writes bool) map[string]any {
	out := rewriteSchema(in, "")
	props, _ := out["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		out["properties"] = props
	}
	var required []any
	if req, ok := out["required"].([]any); ok {
		for _, r := range req {
			if name, _ := r.(string); !toolPathFields[name] {
				required = append(required, r)
			}
		}
	}
	if writes {
		props[fieldMatter] = map[string]any{"type": "string", "description": "The matter the outputs are published on, as core files."}
		props[fieldOutputName] = map[string]any{"type": "string", "description": "Optional name for the output file (or the package folder and its ZIP). RaioPDF's names are used inside a package."}
		required = append(required, fieldMatter)
	}
	if len(required) > zero {
		out["required"] = required
	} else {
		delete(out, "required")
	}
	delete(out, "$schema")
	return out
}

// rewriteSchema copies a JSON schema, rewriting file fields as file references and
// dropping output path fields.
func rewriteSchema(in map[string]any, field string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	if props, ok := in["properties"].(map[string]any); ok {
		np := make(map[string]any, len(props))
		for name, p := range props {
			if toolPathFields[name] {
				continue
			}
			ps, _ := p.(map[string]any)
			switch {
			case toolFileFields[name] && ps["type"] == "string":
				np[name] = map[string]any{"type": "string", "description": fileRefDescription}
			case toolFileListFields[name] && ps["type"] == "array":
				cp := rewriteSchema(ps, name)
				cp["items"] = map[string]any{"type": "string", "description": fileRefDescription}
				cp["description"] = "PDFs in order: ids of your open workspace documents or core file ids."
				np[name] = cp
			case name == fieldContinueFrom:
				np[name] = map[string]any{"type": "string", "description": "The core file id of the previous production's package ZIP (or its manifest JSON), to continue its Bates numbers."}
			case ps != nil:
				np[name] = rewriteSchema(ps, name)
			default:
				np[name] = p
			}
		}
		out["properties"] = np
		if req, ok := in["required"].([]any); ok {
			var keep []any
			for _, r := range req {
				if name, _ := r.(string); !toolPathFields[name] {
					keep = append(keep, r)
				}
			}
			out["required"] = keep
		}
	}
	if items, ok := in["items"].(map[string]any); ok {
		out["items"] = rewriteSchema(items, field)
	}
	return out
}

// agentOutputSchema is a tool's MCP output schema with published and package_zip
// added; output fields hold core file ids.
func agentOutputSchema(in map[string]any, writes bool) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	delete(out, "$schema")
	if !writes {
		return out
	}
	props := map[string]any{}
	if p, ok := in["properties"].(map[string]any); ok {
		for k, v := range p {
			props[k] = v
		}
	}
	pub := map[string]any{"type": "object", "properties": map[string]any{
		"document_id": map[string]any{"type": []any{"string", "null"}, "description": "A working copy of a published PDF, for the next call (null for a file that isn't a PDF)."},
		"file_id":     map[string]any{"type": "string"},
		"name":        map[string]any{"type": "string"},
	}}
	props["published"] = map[string]any{"type": "array", "items": pub, "description": "Every output published on the matter, in order."}
	props["package_zip"] = pub
	out["properties"] = props
	delete(out, "additionalProperties")
	return out
}

func (s *Server) listTools(w http.ResponseWriter, r *http.Request, _ viewer) {
	list, _, err := agentTools()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) getTool(w http.ResponseWriter, r *http.Request, _ viewer) {
	_, byID, err := agentTools()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	t, ok := byID[r.PathValue("tool")]
	if !ok {
		s.fail(w, r, unknownTool())
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func unknownTool() error {
	return &apiError{Status: http.StatusNotFound, Code: "UNKNOWN_TOOL", Msg: "There is no tool by that name. GET /m/pdf/api/tools lists them."}
}

// agentSource is one PDF an agent named: one of the viewer's workspace documents, or a
// core file the viewer can read (its current version).
type agentSource struct {
	Ref          string
	Doc          *docRow
	FileID       string
	VersionID    string
	Name         string
	AttorneyOnly bool
	MatterID     string
	path         string // the copy in the job folder
}

// agentSourceFor resolves a file reference: the viewer's workspace document first,
// then a core file. Whatever the viewer can't reach is 404, as everywhere.
func (s *Server) agentSourceFor(ctx context.Context, v viewer, ref string) (agentSource, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return agentSource{}, invalid("A file field is empty. Name a document id or a file id.")
	}
	if strings.ContainsAny(ref, `/\`) {
		return agentSource{}, invalid("Name files by document id or file id, not by path.")
	}
	d, err := s.docFor(ctx, v, ref)
	if err == nil {
		return agentSource{Ref: ref, Doc: &d, Name: d.Name, AttorneyOnly: d.AttorneyOnly, MatterID: d.MatterID.String}, nil
	}
	if st, _ := statusOf(err); st != http.StatusNotFound {
		return agentSource{}, err
	}
	f, err := s.getFile(ctx, v.Token, ref)
	if err != nil {
		var ce *coreError
		if errors.As(err, &ce) && ce.Status >= http.StatusBadRequest && ce.Status < http.StatusInternalServerError {
			return agentSource{}, notFound()
		}
		return agentSource{}, err
	}
	if f.TrashedAt != nil {
		return agentSource{}, notFound()
	}
	ver, err := s.fileVersion(ctx, v.Token, f, "")
	if err != nil {
		return agentSource{}, err
	}
	if ver.SizeBytes > s.maxInput(s.settings(ctx)) {
		return agentSource{}, errTooLarge
	}
	return agentSource{Ref: ref, FileID: f.ID, VersionID: ver.ID, Name: f.Name, AttorneyOnly: f.AttorneyOnly, MatterID: f.matter()}, nil
}

// stage puts a source's PDF in the job folder under its own name: a link to the working
// copy, or a download of the core file's version.
func (s *Server) stage(ctx context.Context, v viewer, j *job, i int, src *agentSource) error {
	dir := filepath.Join(s.jobDir(j.ID), "in", strconv.Itoa(i))
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	dst := filepath.Join(dir, cleanName(src.Name, "document.pdf"))
	if src.Doc != nil {
		if err := os.Link(s.docPath(src.Doc.ID), dst); err != nil {
			if err := copyInto(s.docPath(src.Doc.ID), dst); err != nil {
				return err
			}
		}
		src.path = dst
		return nil
	}
	if _, _, err := s.downloadVersion(ctx, v.Token, src.FileID, src.VersionID, dst, s.maxInput(s.settings(ctx))); err != nil {
		return err
	}
	if !isPDF(dst) {
		return &serverd.OpError{Code: "INVALID_INPUT", Message: src.Name + " is not a PDF."}
	}
	src.path = dst
	return nil
}

func copyInto(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fileMode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// toolCall is one tool run: its sources and where its outputs go.
type toolCall struct {
	tool         *agentTool
	sources      []*agentSource
	byRef        map[string]*agentSource
	continueFrom string // a core file id
	matterID     string
	outputName   string
	attorneyOnly bool
}

// collectRefs replaces nothing; it lists the file references in args, in order.
func collectRefs(x any, field string, out *[]string) error {
	switch t := x.(type) {
	case map[string]any:
		keys := make([]string, zero, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			val := t[k]
			if toolPathFields[k] {
				return invalid("Paths aren't accepted. Name the matter for outputs with matter_id (and output_name, if you like).")
			}
			switch {
			case toolFileFields[k]:
				ref, ok := val.(string)
				if !ok {
					return invalid("The " + k + " field names one PDF by document id or file id.")
				}
				*out = append(*out, ref)
			case toolFileListFields[k]:
				list, ok := val.([]any)
				if !ok {
					return invalid("The " + k + " field is a list of PDFs by document id or file id.")
				}
				for _, it := range list {
					ref, ok := it.(string)
					if !ok {
						return invalid("The " + k + " list holds something that isn't a document id or file id.")
					}
					*out = append(*out, ref)
				}
			default:
				if err := collectRefs(val, k, out); err != nil {
					return err
				}
			}
		}
	case []any:
		for _, it := range t {
			if err := collectRefs(it, field, out); err != nil {
				return err
			}
		}
	}
	return nil
}

// withPaths returns args with every file reference replaced by its staged path.
func (c *toolCall) withPaths(x any) any {
	switch t := x.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			switch {
			case toolFileFields[k]:
				if ref, ok := val.(string); ok && c.byRef[ref] != nil {
					out[k] = c.byRef[ref].path
					continue
				}
			case toolFileListFields[k]:
				if list, ok := val.([]any); ok {
					paths := make([]any, zero, len(list))
					for _, it := range list {
						ref, _ := it.(string)
						paths = append(paths, c.byRef[ref].path)
					}
					out[k] = paths
					continue
				}
			}
			out[k] = c.withPaths(val)
		}
		return out
	case []any:
		out := make([]any, zero, len(t))
		for _, it := range t {
			out = append(out, c.withPaths(it))
		}
		return out
	default:
		return x
	}
}

// runTool runs one MCP tool for an agent (POST /api/tools/{tool}). It answers 202 with
// a job id, or with ?wait=true the result.
func (s *Server) runTool(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	_, byID, err := agentTools()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tool, ok := byID[r.PathValue("tool")]
	if !ok {
		s.fail(w, r, unknownTool())
		return
	}
	args := map[string]any{}
	if err := readJSON(r, &args); err != nil {
		s.fail(w, r, err)
		return
	}
	c := &toolCall{tool: tool, byRef: map[string]*agentSource{}}
	c.matterID = strings.TrimSpace(asString(args[fieldMatter]))
	c.outputName = strings.TrimSpace(asString(args[fieldOutputName]))
	delete(args, fieldMatter)
	delete(args, fieldOutputName)
	if cf, ok := args[fieldContinueFrom]; ok {
		ref, isStr := cf.(string)
		if !isStr || strings.TrimSpace(ref) == "" {
			s.fail(w, r, invalid("continueFrom names the previous package's ZIP by file id."))
			return
		}
		c.continueFrom = strings.TrimSpace(ref)
		delete(args, fieldContinueFrom)
	}
	var refs []string
	if err := collectRefs(args, "", &refs); err != nil {
		s.fail(w, r, err)
		return
	}
	if strings.Contains(string(mustMarshal(args)), s.c.WorkRoot) {
		s.fail(w, r, invalid("Paths aren't accepted. Name files by document id or file id."))
		return
	}
	if tool.Writes != "" {
		if c.matterID == "" {
			s.fail(w, r, invalid("Name the matter for the outputs (matter_id)."))
			return
		}
		if _, err := s.getMatter(ctx, v.Token, c.matterID); err != nil {
			s.fail(w, r, err)
			return
		}
	} else {
		c.matterID = ""
	}
	if err := s.toolPack(ctx, tool, args); err != nil {
		s.fail(w, r, err)
		return
	}
	var docs []string
	for _, ref := range refs {
		if c.byRef[ref] != nil {
			continue
		}
		src, err := s.agentSourceFor(ctx, v, ref)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		c.byRef[ref] = &src
		c.sources = append(c.sources, &src)
		if src.Doc != nil {
			docs = append(docs, src.Doc.ID)
		}
		c.attorneyOnly = c.attorneyOnly || src.AttorneyOnly
	}
	var cont coreFile
	if c.continueFrom != "" {
		cont, err = s.getFile(ctx, v.Token, c.continueFrom)
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if tool.Name == "build_production_set" && s.boolSetting(s.settings(ctx), "production_attorney_only") {
		c.attorneyOnly = true
	}
	jobMatter := c.matterID
	if jobMatter == "" && len(c.sources) > zero {
		jobMatter = c.sources[zero].MatterID
	}
	event := progressEvent("")
	if tool.Name == "ocr_pdf" {
		event = progressEvent("ocr")
	}
	s.startJob(w, r, v, "", "tool", tool.Name, event, jobMatter, docs, func(ctx context.Context, j *job) (any, error) {
		for i, src := range c.sources {
			if err := s.stage(ctx, v, j, i, src); err != nil {
				return nil, err
			}
		}
		in, _ := c.withPaths(args).(map[string]any)
		if c.continueFrom != "" {
			root, err := s.stageContinuation(ctx, v, j, cont)
			if err != nil {
				return nil, err
			}
			in[fieldContinueFrom] = root
		}
		out := s.jobOut(j.ID)
		if err := os.MkdirAll(out, dirMode); err != nil {
			return nil, err
		}
		switch tool.outputKey {
		case "output":
			in["output"] = filepath.Join(out, c.outputFile())
		case "outputDir":
			dir := filepath.Join(out, c.outputFolder())
			if err := os.MkdirAll(dir, dirMode); err != nil {
				return nil, err
			}
			in["outputDir"] = dir
		}
		s.pushFirmLimits(ctx)
		res, err := s.runJobCall(ctx, j, "/tools/"+tool.Name, in)
		if err != nil {
			return nil, s.scrubErr(err)
		}
		return s.toolResult(ctx, v, j, c, res)
	})
}

func mustMarshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// stem is a file name without its folder and extension.
func stem(name string) string {
	base := filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// outputFile is the output's file name: output_name, or the first source's name with
// the tool's suffix.
func (c *toolCall) outputFile() string {
	if c.outputName != "" {
		return cleanName(c.outputName, "output.pdf")
	}
	suffix := toolSuffix[c.tool.Name]
	if suffix == "" {
		suffix = "output"
	}
	if len(c.sources) == zero {
		return suffix + ".pdf"
	}
	return stem(c.sources[zero].Name) + "-" + suffix + ".pdf"
}

// outputFolder is the folder a tool with outputDir writes into: output_name, or a name
// after the tool.
func (c *toolCall) outputFolder() string {
	name := stem(c.outputName)
	if name == "" || name == "." {
		name = toolSuffix[c.tool.Name]
		if (c.tool.Name == "split_pdf" || c.tool.Name == "bates_stamp_folder") && len(c.sources) > zero {
			name = stem(c.sources[zero].Name) + "-" + name
		}
	}
	if name == "" {
		name = "output"
	}
	return name
}

// stageContinuation puts a previous production package (its ZIP, or its manifest) in
// the job folder and returns the package root, as read_production_continuation does.
func (s *Server) stageContinuation(ctx context.Context, v viewer, j *job, f coreFile) (string, error) {
	ver, err := s.fileVersion(ctx, v.Token, f, "")
	if err != nil {
		return "", err
	}
	limit := s.maxInput(s.settings(ctx))
	dl := filepath.Join(s.jobDir(j.ID), "continue-download")
	if _, _, err := s.downloadVersion(ctx, v.Token, f.ID, ver.ID, dl, limit); err != nil {
		return "", err
	}
	pkg := filepath.Join(s.jobDir(j.ID), "continue")
	if strings.HasSuffix(strings.ToLower(f.Name), ".zip") {
		if err := unzipInto(dl, pkg, limit); err != nil {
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

// toolPack sets the court pack a filing tool uses. With none named it is the
// default_pack setting (batch_cleanup runs no filing checks without a pack).
func (s *Server) toolPack(ctx context.Context, tool *agentTool, args map[string]any) error {
	props, _ := tool.InputSchema["properties"].(map[string]any)
	switch {
	case props[fieldPack] != nil:
		return s.checkPack(ctx, args, fieldPack, true)
	case props[fieldPackID] != nil:
		return s.checkPack(ctx, args, fieldPackID, false)
	}
	return nil
}

// checkPack checks the court pack args[field] names, or with none named the default_pack
// setting when orDefault (and otherwise no pack). RaioPDF's one-shot lane, which the
// package builders and filing tools run in, reads bundled packs only, so a firm pack, or
// a bundled pack the firm changed, is refused here rather than run with rules the firm
// didn't choose; the app's Prepare for Filing merges firm values.
func (s *Server) checkPack(ctx context.Context, args map[string]any, field string, orDefault bool) error {
	id := strings.TrimSpace(asString(args[field]))
	if id == "" && !orDefault {
		return nil
	}
	if id == "" {
		id = s.settings(ctx)["default_pack"]
	}
	packs, err := s.packList(ctx)
	if err != nil {
		return err
	}
	for _, p := range packs {
		if p.ID != id {
			continue
		}
		if p.Source == "firm" || p.FirmValues > zero {
			return conflict("FIRM_PACK_VALUES", "The "+p.Name+" pack has firm settings, which this tool can't apply. Use Prepare for Filing in the PDF app, or an admin can reset the firm values.")
		}
		args[field] = id
		return nil
	}
	return invalid("There is no court pack " + id + ". GET /m/pdf/api/packs lists them.")
}

// workPath matches a path in the work folder inside a longer text.
func (s *Server) workPath() *regexp.Regexp {
	return regexp.MustCompile(regexp.QuoteMeta(filepath.Clean(s.c.WorkRoot)) + `(?:/[^\s"'<>()\[\]{},;]*)?`)
}

// scrubText replaces every work folder path in a text with its last name, so no host
// path reaches the caller.
func (s *Server) scrubText(text string) string {
	return s.workPath().ReplaceAllStringFunc(text, func(p string) string {
		base := filepath.Base(p)
		if filepath.Clean(p) == filepath.Clean(s.c.WorkRoot) {
			return "the work folder"
		}
		return base
	})
}

func (s *Server) scrubErr(err error) error {
	var oe *serverd.OpError
	if errors.As(err, &oe) {
		cp := *oe
		cp.Message = s.scrubText(cp.Message)
		return &cp
	}
	return err
}

// toolResult publishes a tool's outputs on the call's matter and answers its result
// with every output path replaced by the published core file id, every source path by
// the reference the caller sent, and published (and package_zip) added.
func (s *Server) toolResult(ctx context.Context, v viewer, j *job, c *toolCall, res json.RawMessage) (any, error) {
	var x any
	if err := json.Unmarshal(res, &x); err != nil {
		return nil, err
	}
	out := s.jobOut(j.ID)
	var files []string
	_ = filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	if c.tool.Writes != "" && len(files) == zero {
		return nil, &serverd.OpError{Code: "OP_FAILED", Message: "The tool reported no output."}
	}
	var zipPath string
	if c.tool.Writes == "package" {
		zipPath = filepath.Join(s.jobDir(j.ID), c.outputFolder()+".zip")
		if err := zipDir(out, zipPath); err != nil {
			return nil, err
		}
	}
	byPath := map[string]published{}
	list := make([]published, zero, len(files))
	for _, p := range files {
		name := filepath.Base(p)
		f, err := s.publishOutput(ctx, v, c.matterID, name, p, c.attorneyOnly)
		if err != nil {
			return nil, err
		}
		pub := published{FileID: f.ID, Name: name}
		if strings.HasSuffix(strings.ToLower(name), ".pdf") {
			d, err := s.newDoc(ctx, docRow{UserID: v.UserID, Name: name, AttorneyOnly: c.attorneyOnly, Origin: "file",
				MatterID: sql.NullString{String: c.matterID, Valid: true}, FileID: sql.NullString{String: f.ID, Valid: true},
				VersionID: sql.NullString{String: deref(f.CurrentVersionID), Valid: f.CurrentVersionID != nil}}, p)
			if err != nil {
				return nil, err
			}
			id := d.ID
			pub.DocumentID = &id
		}
		byPath[p] = pub
		list = append(list, pub)
	}
	var zipPub *published
	if zipPath != "" {
		name := filepath.Base(zipPath)
		f, err := s.publishOutput(ctx, v, c.matterID, name, zipPath, c.attorneyOnly)
		if err != nil {
			return nil, err
		}
		zipPub = &published{FileID: f.ID, Name: name}
	}
	staged := map[string]string{}
	for _, src := range c.sources {
		staged[filepath.Clean(src.path)] = src.Ref
	}
	if c.tool.Writes == "package" {
		// The package tools name their outputs relative to the package (RaioPDF's
		// packageRelativePath); resolve them there so they map to the published files.
		x = absPackagePaths(x, packageRootIn(x, filepath.Join(out, c.outputFolder())))
	}
	root := filepath.Clean(s.c.WorkRoot)
	mapped, err := mapStrings(x, func(_, str string) (any, string, bool, error) {
		if !strings.Contains(str, root) {
			return nil, "", false, nil
		}
		clean := filepath.Clean(str)
		if ref, ok := staged[clean]; ok {
			return ref, "", true, nil
		}
		if pub, ok := byPath[clean]; ok {
			return pub.FileID, "", true, nil
		}
		if clean == out || strings.HasPrefix(clean, out+string(filepath.Separator)) {
			// A folder of the outputs: the package ZIP stands for it.
			if zipPub != nil {
				return zipPub.FileID, "", true, nil
			}
			return nil, "", true, nil
		}
		if filepath.IsAbs(str) && !strings.ContainsAny(str, " \n") {
			return nil, "", true, nil
		}
		return s.scrubText(str), "", true, nil
	})
	if err != nil {
		return nil, err
	}
	m, ok := mapped.(map[string]any)
	if !ok {
		m = map[string]any{"result": mapped}
	}
	if c.tool.Writes != "" {
		m["published"] = list
	}
	if zipPub != nil {
		m["package_zip"] = zipPub
	}
	return m, nil
}
