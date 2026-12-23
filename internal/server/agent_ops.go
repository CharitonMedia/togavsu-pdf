package server

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
)

// The agent API's op lane (PRD section 6): every raio-serverd op (RaioPDF's path ops and
// shell commands, docs/contracts/serverd.md) at POST /api/ops/{op}, with the Tauri
// command's own arguments. A file argument (grant, inputGrant, inputGrants, a source's
// or exhibit's grant, and the rest of the grant fields) names a workspace document id or
// a core file id; a core file is opened as a working copy for the caller first. The op
// then runs exactly as the app's host command does (host.go), with the same checks:
// outputs are published on matter_id when the op names one (builders, binders, splits
// and protect always need one), and otherwise come back as new unsaved document ids.

// opArg is one argument an op takes. Required, optional and defaulted arguments follow
// what raio-serverd parses (raio/apps/serverd/op-args.json, which its tests hold to its
// Rust argument structs, and this package's tests hold these schemas to): an argument
// raio-serverd requires is Req, or has a Default the module sends when the caller leaves
// it out.
type opArg struct {
	Name string
	Type string // file, files, string, integer, number, boolean, object, array, strings, integers, grants
	Req  bool
	Desc string
	// Default is sent when the call leaves the argument out (RaioPDF's own default).
	Default any
	// Filled says the module fills the argument when the call leaves it out, from
	// something other than a fixed default (a court pack from the default_pack setting).
	Filled bool
	// Items are the fields of an object argument, or of each item of a grants list.
	Items []opArg
}

// agentOp is one op as the agent API offers it.
type agentOp struct {
	Name    string
	Summary string
	Args    []opArg
	// Matter: "required" when outputs are always published, "optional" when they are
	// published if matter_id is named and are unsaved documents otherwise, "" for an op
	// with no outputs.
	Matter string
	// Short ops answer at once; the rest run as jobs.
	Short bool
}

var (
	argGrant   = opArg{Name: "grant", Type: "file", Req: true, Desc: "The PDF."}
	argOptions = opArg{Name: "options", Type: "object", Req: true, Desc: "RaioPDF's options for this op (the same option object the app sends)."}
	// argPlacement is a stamp's place on the page.
	argPlacement = func(name string) opArg {
		return opArg{Name: name, Type: "object", Desc: "{edge: header or footer, align: left, center or right}."}
	}
)

// agentOps lists the ops, in the order the help page gives them.
var agentOps = []agentOp{
	{Name: "status", Summary: "Which ops the engine can run now and which programs it has", Short: true},
	{Name: "page_count", Summary: "Count pages", Short: true, Args: []opArg{argGrant}},
	{Name: "document_facts", Summary: "Page count, size, encryption and other facts", Short: true, Args: []opArg{argGrant}},
	{Name: "inspect_protection", Summary: "Whether a PDF is protected and what a password opens", Short: true, Args: []opArg{argGrant,
		{Name: "password", Type: "string", Default: "", Desc: "A password to try (none by default). It is never logged or stored."}}},
	{Name: "protect", Summary: "Make an AES-256 protected copy (published under output_name)", Matter: "required", Args: []opArg{
		{Name: "inputGrant", Type: "file", Req: true, Desc: "The PDF to protect."},
		{Name: "openPassword", Type: "string", Req: true, Desc: "The open password. It travels in this request only and is never logged or stored."},
		{Name: "allowPrinting", Type: "boolean", Default: true, Desc: "Allow printing (the default, as in the app)."},
		{Name: "allowCopying", Type: "boolean", Default: true, Desc: "Allow copying text (the default, as in the app)."}}},
	{Name: "decrypt", Summary: "Remove a password", Matter: "optional", Args: []opArg{argGrant,
		{Name: "password", Type: "string", Req: true, Desc: "The open password. It is never logged or stored."}}},
	{Name: "extract_pages", Summary: "Copy chosen pages into a new PDF", Matter: "optional", Args: []opArg{argGrant,
		{Name: "pageIndexes", Type: "integers", Req: true, Desc: "Pages to keep, counted from 0."}}},
	{Name: "merge", Summary: "Join PDFs in order", Matter: "optional", Args: []opArg{
		{Name: "inputGrants", Type: "files", Req: true, Desc: "The PDFs, in order."}}},
	{Name: "insert_pages", Summary: "Insert another PDF's pages", Matter: "optional", Args: []opArg{argGrant,
		{Name: "insertGrant", Type: "file", Req: true, Desc: "The PDF whose pages go in."},
		{Name: "atIndex", Type: "integer", Req: true, Desc: "Where they go, counted from 0."}}},
	{Name: "replace_page", Summary: "Replace one page with another PDF's page", Matter: "optional", Args: []opArg{argGrant,
		{Name: "replacementGrant", Type: "file", Req: true, Desc: "The PDF with the new page."},
		{Name: "pageIndex", Type: "integer", Req: true, Desc: "The page to replace, counted from 0."}}},
	{Name: "split_by_max_bytes", Summary: "Split a PDF into parts under a size limit", Matter: "required", Args: []opArg{argGrant,
		{Name: "maxBytes", Type: "integer", Req: true, Desc: "The largest part, in bytes. Ask the person for the court's limit."}}},
	{Name: "repair", Summary: "Repair a damaged PDF", Matter: "optional", Args: []opArg{argGrant}},
	{Name: "linearize", Summary: "Make a PDF fast to open on the web", Matter: "optional", Args: []opArg{argGrant}},
	{Name: "compress", Summary: "Make a smaller copy", Matter: "optional", Args: []opArg{argGrant}},
	{Name: "scrub_metadata", Summary: "Remove metadata", Matter: "optional", Args: []opArg{argGrant}},
	{Name: "sanitize", Summary: "Remove scripts, attachments and links", Matter: "optional", Args: []opArg{argGrant}},
	{Name: "normalize", Summary: "Rewrite a PDF cleanly for filing", Matter: "optional", Args: []opArg{argGrant}},
	{Name: "bates_stamp", Summary: "Bates number every page", Matter: "optional", Args: []opArg{argGrant, argOptions}},
	{Name: "page_numbers", Summary: "Add page numbers", Matter: "optional", Args: []opArg{argGrant, argOptions}},
	{Name: "watermark", Summary: "Add a watermark", Matter: "optional", Args: []opArg{argGrant, argOptions}},
	{Name: "ocr", Summary: "Make a scanned PDF searchable", Matter: "optional", Args: []opArg{argGrant,
		{Name: "mode", Type: "string", Desc: "skip-text (the default) or force-ocr."},
		{Name: "pageIndexes", Type: "integers", Desc: "Only these pages, counted from 0."},
		{Name: "languages", Type: "strings", Desc: "Tesseract languages (the OCR languages setting lists what is offered)."},
		{Name: "deskew", Type: "boolean"}}},
	{Name: "redact_areas", Summary: "Verified redaction of page areas", Matter: "optional", Args: []opArg{argGrant,
		{Name: "areas", Type: "array", Req: true, Desc: "Areas: {pageIndex, x, y, w, h} in PDF points."}}},
	{Name: "prepare_filing", Summary: "Run a Prepare for Filing plan", Matter: "optional", Args: []opArg{argGrant,
		{Name: "plan", Type: "object", Req: true, Desc: "The app's filing plan, built from the effective court pack (GET /m/pdf/api/packs/{id})."}}},
	{Name: "build_binder", Summary: "Build an exhibit binder", Matter: "required", Args: []opArg{argGrant,
		{Name: "exhibits", Type: "grants", Req: true, Desc: "Exhibits in order.", Items: []opArg{
			{Name: "kind", Type: "string", Default: "grant", Desc: "grant (the only kind the agent API takes)."},
			{Name: "grant", Type: "file", Req: true, Desc: "The exhibit PDF."},
			{Name: "label", Type: "string", Req: true, Desc: "The exhibit's label, like Exhibit A."},
			{Name: "description", Type: "string"}, {Name: "sourceFileName", Type: "string"}}},
		{Name: "options", Type: "object", Default: map[string]any{"slipSheets": false}, Desc: "RaioPDF's binder options. The default is no slip sheets, as in the app."},
		{Name: "outputName", Type: "string", Default: "binder.pdf", Desc: "The binder's file name."}}},
	{Name: "apply_edits", Summary: "Apply annotations, form fill and flatten", Matter: "optional", Args: []opArg{argGrant,
		{Name: "payload", Type: "object", Req: true, Desc: "The edits, as the app sends them.", Items: []opArg{
			{Name: "edits", Type: "array", Req: true, Desc: "RaioPDF's edits."},
			{Name: "applyOptions", Type: "object"}, {Name: "flatten", Type: "boolean"},
			{Name: "outputName", Type: "string", Default: "edited.pdf", Desc: "The edited copy's file name."}}}}},
	{Name: "pdfa_convert", Summary: "Convert a PDF to PDF/A", Matter: "optional", Args: []opArg{argGrant,
		{Name: "flavor", Type: "string", Desc: "pdfa-1, pdfa-2b (the default) or pdfa-3b."},
		{Name: "strict", Type: "boolean", Desc: "Refuse to write a non-conformant file (false by default)."}}},
	{Name: "replace_text", Summary: "Replace literal text across selected pages", Matter: "optional", Args: []opArg{argGrant,
		{Name: "operations", Type: "array", Req: true, Desc: "Ordered literal replacements: [{find, replace}]."},
		{Name: "wholeWord", Type: "boolean", Desc: "Match ASCII word boundaries only (false by default)."},
		{Name: "pageIndexes", Type: "integers", Desc: "Pages to search, counted from 0 (every page by default)."},
		{Name: "allowSignatureInvalidation", Type: "boolean", Desc: "Required to rewrite a signed PDF."},
		{Name: "allowPdfAIdentificationRemoval", Type: "boolean", Desc: "Required to rewrite a PDF/A document."}}},
	{Name: "table_of_authorities", Summary: "Build a Table of Authorities PDF, standalone or prepended to the brief", Matter: "optional", Args: []opArg{argGrant,
		{Name: "entries", Type: "array", Desc: "Reviewed entries [{kind, citation, pages}] (1-based pages). Leave out to detect citations from the PDF."},
		{Name: "title", Type: "string", Desc: "Heading for the table (Table of Authorities by default)."},
		{Name: "passimThreshold", Type: "integer", Desc: "Use passim when an authority appears on more than this many pages (5 by default)."},
		{Name: "prepend", Type: "boolean", Desc: "Prepend the table to the source PDF and shift page numbers and bookmarks (false by default)."}}},
	{Name: "build_production_set", Summary: "Build a production set: Bates PDFs, index, DAT, privilege log and ZIP", Matter: "required", Args: []opArg{
		{Name: "sources", Type: "grants", Req: true, Desc: "Sources in production order.", Items: []opArg{
			{Name: "grant", Type: "file", Req: true, Desc: "The source PDF."},
			{Name: "designation", Type: "string", Desc: "A confidentiality designation stamped on the source."},
			{Name: "designationPages", Type: "string", Desc: "Pages the designation goes on, like 1-3,7 (every page by default)."},
			{Name: "custodian", Type: "string", Desc: "The load file's custodian."},
			{Name: "status", Type: "string", Desc: "produce (the default), produce-redacted or withhold."},
			{Name: "privilegeAsserted", Type: "string", Desc: "The privilege asserted; required to withhold."},
			{Name: "basis", Type: "string", Desc: "The privilege log's description."}}},
		{Name: "prefix", Type: "string", Req: true, Desc: "The Bates prefix. Ask the person."},
		{Name: "start", Type: "integer", Desc: "The first Bates number (1 by default)."},
		{Name: "digits", Type: "integer", Desc: "Zero-padded width (6 by default)."},
		{Name: "includeIndex", Type: "boolean", Default: true, Desc: "Write the production index PDF and CSV."},
		{Name: "includeFilenameInIndex", Type: "boolean", Default: true, Desc: "List file names in the index."},
		{Name: "combinedPdf", Type: "boolean", Default: false, Desc: "Also write one combined PDF."},
		{Name: "includeLoadFiles", Type: "boolean", Default: false, Desc: "Write a DAT load file."},
		{Name: "includeFilenameInPrivilegeLog", Type: "boolean", Default: true, Desc: "List file names in the privilege log."},
		{Name: "volumeSizeMb", Type: "number", Desc: "Split volumes at this size."},
		argPlacement("batesPlacement"), argPlacement("designationPlacement"),
		{Name: "stampFontSizePt", Type: "number"},
		{Name: "continueFrom", Type: "object", Desc: "Continue a previous production's Bates numbers: {\"file_id\"} of its package ZIP or manifest JSON. The module downloads it and passes its package folder on."},
		{Name: "continuationOverrideReason", Type: "string", Desc: "Why the numbers differ from the prior production's."},
		{Name: "duplicateHandling", Type: "string", Desc: "produce-all (the default) or produce-once."},
		{Name: "withheldHandling", Type: "string", Desc: "slip-sheet (the default) or omit."}}},
	{Name: "batch_cleanup", Summary: "Run cleanup steps on many PDFs", Matter: "required", Args: []opArg{
		{Name: "inputGrants", Type: "files", Req: true, Desc: "The PDFs."},
		{Name: "packId", Type: "string", Desc: "A court pack whose rules the cleanup follows."},
		{Name: "operations", Type: "object", Req: true, Desc: "Every step, as the app sends them. POST /m/pdf/api/tools/batch_cleanup takes RaioPDF's defaults instead.", Items: []opArg{
			{Name: "ocrMode", Type: "string", Req: true, Desc: "auto-image-only, skip-text, force-ocr or off."},
			{Name: "compress", Type: "boolean", Req: true}, {Name: "sanitize", Type: "boolean", Req: true},
			{Name: "scrubMetadata", Type: "boolean", Req: true}, {Name: "repair", Type: "boolean", Req: true},
			{Name: "splitBySize", Type: "boolean", Req: true}, {Name: "splitSizeMb", Type: "number", Req: true},
			{Name: "normalizePages", Type: "boolean", Req: true}}}}},
	{Name: "build_filing_packet", Summary: "Build a filing packet", Matter: "required", Args: []opArg{
		{Name: "sources", Type: "grants", Req: true, Desc: "Sources in upload order.", Items: []opArg{
			{Name: "grant", Type: "file", Req: true, Desc: "The source PDF."},
			{Name: "displayName", Type: "string", Desc: "The name the packet's reports use."}}},
		{Name: "pack", Type: "string", Filled: true, Desc: "The court pack id (the default_pack setting by default). Ask the person which court."},
		{Name: "layoutMode", Type: "string", Default: "separate-files", Desc: "separate-files (the default) or combined-pdf."},
		{Name: "prefixFilenames", Type: "boolean", Default: true, Desc: "Number the upload file names (the default)."},
		{Name: "selectedStepIds", Type: "strings", Req: true, Desc: "The prep steps to run, as the app lists them for the pack. POST /m/pdf/api/tools/build_filing_packet takes the pack's own steps instead."},
		{Name: "maxFileBytes", Type: "integer"}, {Name: "maxEnvelopeBytes", Type: "integer"}, {Name: "splitSizeMb", Type: "number"}}},
	{Name: "read_production_continuation", Summary: "Read a previous production package to continue its Bates numbers", Args: []opArg{
		{Name: "file_id", Type: "string", Req: true, Desc: "The core file id of the previous package's ZIP or manifest JSON."}}},
	{Name: "render_template", Summary: "Render a formbook caption or cover page as an unsaved document", Short: true, Args: []opArg{
		{Name: "court", Type: "string", Req: true, Desc: "A court from GET /m/pdf/api/templates."},
		{Name: "doctype", Type: "string", Req: true}, {Name: "part", Type: "string", Req: true, Desc: "caption or cover."},
		{Name: "fields", Type: "object", Filled: true, Desc: "The caption fields the template lists (none by default)."}}},
}

func opByName(name string) *agentOp {
	for i := range agentOps {
		if agentOps[i].Name == name {
			return &agentOps[i]
		}
	}
	return nil
}

// argSchema is one argument's JSON schema.
func argSchema(a opArg) map[string]any {
	file := map[string]any{"type": "string", "description": fileRefDescription}
	var sch map[string]any
	switch a.Type {
	case "file":
		sch = file
	case "files":
		sch = map[string]any{"type": "array", "items": file}
	case "strings":
		sch = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	case "integers":
		sch = map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}
	case "grants":
		item := objectSchema(a.Items)
		if len(a.Items) == zero {
			item = map[string]any{"type": "object", "properties": map[string]any{"grant": file}, "additionalProperties": true}
		}
		sch = map[string]any{"type": "array", "items": item}
	case "object":
		sch = objectSchema(a.Items)
	case "array":
		sch = map[string]any{"type": "array", "items": map[string]any{}}
	default:
		sch = map[string]any{"type": a.Type}
	}
	cp := map[string]any{}
	for k, v := range sch {
		cp[k] = v
	}
	if a.Desc != "" {
		cp["description"] = a.Desc
	}
	if a.Default != nil {
		cp["default"] = a.Default
	}
	return cp
}

// objectSchema is an object with the fields given (any fields when none are).
func objectSchema(fields []opArg) map[string]any {
	sch := map[string]any{"type": "object", "additionalProperties": true}
	if len(fields) == zero {
		return sch
	}
	props := map[string]any{}
	var req []string
	for _, f := range fields {
		props[f.Name] = argSchema(f)
		if f.Req {
			req = append(req, f.Name)
		}
	}
	sch["properties"] = props
	if len(req) > zero {
		sch["required"] = req
	}
	return sch
}

// withDefaults fills every argument the call left out that has a default, at any depth
// the op describes (an object's fields, each item of a grants list).
func withDefaults(args map[string]any, spec []opArg) {
	for _, a := range spec {
		v, ok := args[a.Name]
		if !ok && a.Default != nil {
			args[a.Name] = cloneJSON(a.Default)
			continue
		}
		if len(a.Items) == zero || !ok {
			continue
		}
		switch t := v.(type) {
		case map[string]any:
			withDefaults(t, a.Items)
		case []any:
			for _, it := range t {
				if m, isMap := it.(map[string]any); isMap {
					withDefaults(m, a.Items)
				}
			}
		}
	}
}

// opView is an op as GET /api/ops lists it.
type opView struct {
	Name        string         `json:"name"`
	Summary     string         `json:"summary"`
	Answers     string         `json:"answers"` // "at once" or "job"
	Matter      string         `json:"matter"`  // "required", "optional" or "none"
	InputSchema map[string]any `json:"input_schema"`
}

func (o agentOp) view() opView {
	props := map[string]any{}
	var req []string
	for _, a := range o.Args {
		props[a.Name] = argSchema(a)
		if a.Req {
			req = append(req, a.Name)
		}
	}
	matter := o.Matter
	switch matter {
	case "required":
		props[fieldMatter] = map[string]any{"type": "string", "description": "The matter the outputs are published on, as core files."}
		req = append(req, fieldMatter)
	case "optional":
		props[fieldMatter] = map[string]any{"type": "string", "description": "Publish the outputs on this matter. Without it they come back as unsaved document ids."}
	case "":
		matter = "none"
	}
	if o.Name == "protect" {
		props[fieldOutputName] = map[string]any{"type": "string", "description": "The protected copy's file name."}
	}
	if o.Name == "render_template" {
		props[fieldMatter] = map[string]any{"type": "string", "description": "The matter the rendered document belongs to, for Save."}
		matter = "optional"
	}
	sch := map[string]any{"type": "object", "properties": props, "additionalProperties": true}
	if len(req) > zero {
		sch["required"] = req
	}
	answers := "job"
	if o.Short {
		answers = "at once"
	}
	return opView{Name: o.Name, Summary: o.Summary, Answers: answers, Matter: matter, InputSchema: sch}
}

func (s *Server) listOps(w http.ResponseWriter, r *http.Request, _ viewer) {
	out := make([]opView, zero, len(agentOps))
	for _, o := range agentOps {
		out = append(out, o.view())
	}
	writeJSON(w, http.StatusOK, out)
}

func unknownOp() error {
	return &apiError{Status: http.StatusNotFound, Code: "UNKNOWN_OP", Msg: "There is no op by that name. GET /m/pdf/api/ops lists them."}
}

// jobKindKey names the kind a request's job is recorded as ("op" for this lane; the
// host commands' own handlers record "host").
type jobKindKey struct{}

// refsToDocs replaces every core file id under a grant field with a working copy's
// document id, opening the file for the viewer; the viewer's own document ids stay.
// What the viewer can't reach is 404.
func (s *Server) refsToDocs(ctx context.Context, v viewer, x any) (any, error) {
	resolve := func(ref string) (string, error) {
		src, err := s.agentSourceFor(ctx, v, ref)
		if err != nil {
			return "", err
		}
		if src.Doc != nil {
			return src.Doc.ID, nil
		}
		// The route holds no writes of its own (it may wait for a job that needs its
		// hold), so opening the working copy, a download and a row, holds here and lets
		// go before any job is queued or waited on.
		done, err := s.begin(ctx)
		if err != nil {
			return "", err
		}
		defer done()
		d, _, err := s.openFile(context.WithValue(ctx, heldKey{}, true), v, src.FileID, src.VersionID, false)
		if err != nil {
			return "", err
		}
		return d.ID, nil
	}
	switch t := x.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			switch {
			case grantKey(k):
				if ref, ok := val.(string); ok {
					id, err := resolve(ref)
					if err != nil {
						return nil, err
					}
					out[k] = id
					continue
				}
			case grantsKey(k):
				if list, ok := val.([]any); ok {
					ids := make([]any, zero, len(list))
					for _, it := range list {
						ref, ok := it.(string)
						if !ok {
							return nil, invalid("A list of PDFs holds something that isn't a document id or file id.")
						}
						id, err := resolve(ref)
						if err != nil {
							return nil, err
						}
						ids = append(ids, id)
					}
					out[k] = ids
					continue
				}
			}
			w, err := s.refsToDocs(ctx, v, val)
			if err != nil {
				return nil, err
			}
			out[k] = w
		}
		return out, nil
	case []any:
		out := make([]any, zero, len(t))
		for _, it := range t {
			w, err := s.refsToDocs(ctx, v, it)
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

// opOutputFields are output locations and internal fields an agent never sends:
// the matter goes in matter_id and firmPack is filled by the module.
var opOutputFields = []string{"output_dir", "outputDir", "target", "directoryGrant", fieldFirmPack}

// runOp runs one op for an agent (POST /api/ops/{op}).
func (s *Server) runOp(w http.ResponseWriter, r *http.Request, v viewer) {
	op := opByName(r.PathValue("op"))
	if op == nil {
		s.fail(w, r, unknownOp())
		return
	}
	args := map[string]any{}
	if err := readJSON(r, &args); err != nil {
		s.fail(w, r, err)
		return
	}
	matter := strings.TrimSpace(asString(args[fieldMatter]))
	outName := strings.TrimSpace(asString(args[fieldOutputName]))
	delete(args, fieldMatter)
	delete(args, fieldOutputName)
	for _, k := range opOutputFields {
		if _, ok := args[k]; ok {
			s.fail(w, r, invalid("Name the matter for outputs with matter_id; output locations aren't accepted."))
			return
		}
	}
	if strings.Contains(string(mustMarshal(args)), filepath.Clean(s.c.WorkRoot)) {
		s.fail(w, r, invalid("Paths aren't accepted. Name files by document id or file id."))
		return
	}
	ctx := context.WithValue(r.Context(), jobKindKey{}, "op")
	r = r.WithContext(ctx)
	var err error
	switch op.Name {
	case "render_template":
		var in renderInput
		if err := json.Unmarshal(mustMarshal(args), &in); err != nil {
			s.fail(w, r, invalid("The template request isn't in the right shape."))
			return
		}
		in.MatterID = matter
		// Rendering writes a document at once (no job), and the route holds nothing for
		// it: hold here for the whole render.
		done, err := s.begin(ctx)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		defer done()
		s.renderTemplateWith(w, r.WithContext(context.WithValue(ctx, heldKey{}, true)), v, in)
		return
	case "read_production_continuation":
		s.productionContinuation(w, r, v, "", args)
		return
	}
	if op.Matter == "required" && matter == "" {
		s.fail(w, r, invalid("Name the matter for the outputs (matter_id)."))
		return
	}
	// raio-serverd requires some arguments the schema lets a caller leave out; they get
	// RaioPDF's own defaults here, and a court pack the firm's default_pack.
	withDefaults(args, op.Args)
	switch op.Name {
	case "build_filing_packet":
		err = s.checkPack(ctx, v.Token, args, fieldPack, true)
	case "batch_cleanup":
		err = s.checkPack(ctx, v.Token, args, fieldPackID, false)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	resolved, err := s.refsToDocs(ctx, v, args)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	args = resolved.(map[string]any)
	switch {
	case op.Short:
		s.agentShortOp(w, r, v, op.Name, args)
	case op.Name == "protect":
		args["target"] = map[string]any{"matter_id": matter, "name": outName}
		s.protectToTarget(w, r, v, "", args)
	case builders[op.Name]:
		args["outputDir"] = map[string]any{"matter_id": matter}
		s.builder(w, r, v, op.Name, "", args)
	case matter != "":
		args["outputDir"] = map[string]any{"matter_id": matter}
		s.pathOpBuilder(w, r, v, op.Name, "", args)
	default:
		s.pathOpJob(w, r, v, op.Name, "", args)
	}
}

// agentShortOp runs a quick op and answers its result with source paths back as
// document ids and no other work folder path.
func (s *Server) agentShortOp(w http.ResponseWriter, r *http.Request, v viewer, op string, args map[string]any) {
	ctx := r.Context()
	in, src, err := s.toPaths(ctx, v, args)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.c.Serverd.Run(ctx, "/ops/"+op, s.newID(), in, nil)
	if err != nil {
		s.fail(w, r, s.scrubErr(err))
		return
	}
	var x any
	if err := json.Unmarshal(res, &x); err != nil {
		s.fail(w, r, err)
		return
	}
	root := filepath.Clean(s.c.WorkRoot)
	mapped, err := mapStrings(x, func(_, str string) (any, string, bool, error) {
		if !strings.Contains(str, root) {
			return nil, "", false, nil
		}
		if id, ok := src.idOf(s, str); ok {
			return id, "", true, nil
		}
		return s.scrubText(str), "", true, nil
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mapped)
}
