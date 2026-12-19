package server

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// -write-openapi writes docs/openapi.json from the routes:
//
//	go test ./internal/server -run TestOpenAPIDocumentIsCheckedIn -args -write-openapi
var writeOpenAPI = flag.Bool("write-openapi", false, "write docs/openapi.json from the routes")

const openapiFile = "../../docs/openapi.json"

func bareServer(t *testing.T) *Server {
	t.Helper()
	s, err := New(Config{WorkRoot: t.TempDir(), NoBackground: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func openapiText(t *testing.T, s *Server) []byte {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s.openapiDoc()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// The OpenAPI document in the repository is the one the module serves.
func TestOpenAPIDocumentIsCheckedIn(t *testing.T) {
	s := bareServer(t)
	want := openapiText(t, s)
	if *writeOpenAPI {
		if err := os.WriteFile(openapiFile, want, fileMode); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(openapiFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("docs/openapi.json is out of date with the routes; write it again:\n  go test ./internal/server -run TestOpenAPIDocumentIsCheckedIn -args -write-openapi")
	}
}

// Every API route has an OpenAPI entry with an operationId; only the engine proxy (the
// Stirling engine's own API) and the document itself have none.
func TestEveryAPIRouteHasAnOpenAPIEntry(t *testing.T) {
	s := bareServer(t)
	exempt := map[string]bool{"/api/engine/{rest...}": true, "/api/openapi.json": true}
	doc := s.openapiDoc()
	paths := doc["paths"].(map[string]map[string]any)
	seen := map[string]bool{}
	for _, rt := range s.routes() {
		if !strings.HasPrefix(rt.Path, "/api/") || exempt[rt.Path] {
			continue
		}
		if rt.Op == "" {
			t.Errorf("%s %s has no operationId, so it isn't in openapi.json", rt.Method, rt.Path)
			continue
		}
		if seen[rt.Op] {
			t.Errorf("operationId %s twice", rt.Op)
		}
		seen[rt.Op] = true
		entry, ok := paths[prefix+rt.Path][strings.ToLower(rt.Method)].(map[string]any)
		if !ok || entry["operationId"] != rt.Op {
			t.Errorf("%s %s is missing from openapi.json", rt.Method, rt.Path)
		}
	}
	for _, want := range []string{"listTools", "getTool", "runTool", "listOps", "runOp"} {
		if !seen[want] {
			t.Errorf("no route for %s", want)
		}
	}
}

// The 28 RaioPDF MCP tools are all offered, with file fields as file references, no path
// fields left, and matter_id required where the tool writes.
func TestAgentToolsAreEveryMCPToolWithFileReferences(t *testing.T) {
	list, byID, err := agentTools()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"raiopdf_health", "raiopdf_diagnostics", "pdf_page_count", "ocr_pdf", "merge_pdfs", "rotate_pages",
		"compress_pdf", "remove_encryption", "sanitize_pdf", "scrub_metadata", "build_exhibit_binder", "build_cover_page",
		"detect_authorities", "bates_stamp", "bates_stamp_folder", "build_production_set", "batch_cleanup", "page_numbers",
		"split_pdf", "extract_pages", "redact_terms", "locate_text", "highlight_text", "underline_text", "strikethrough_text",
		"add_comment", "prepare_for_filing", "build_filing_packet"}
	if len(list) != len(want) {
		t.Fatalf("%d tools, want %d", len(list), len(want))
	}
	for _, name := range want {
		if byID[name] == nil {
			t.Errorf("no tool %s", name)
		}
	}
	for _, tool := range list {
		raw, _ := json.Marshal(tool.InputSchema)
		text := string(raw)
		for _, bad := range []string{`"output":`, `"outputDir":`, "Absolute path", "$schema"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s input schema still has %s", tool.Name, bad)
			}
		}
		req, _ := tool.InputSchema["required"].([]any)
		hasMatter := false
		for _, r := range req {
			if r == fieldMatter {
				hasMatter = true
			}
		}
		if (tool.Writes != "") != hasMatter {
			t.Errorf("%s writes %q but matter_id required is %v", tool.Name, tool.Writes, hasMatter)
		}
	}
	for name, writes := range map[string]string{"ocr_pdf": "file", "split_pdf": "files", "build_production_set": "package",
		"batch_cleanup": "package", "build_filing_packet": "package", "locate_text": "", "pdf_page_count": "", "prepare_for_filing": ""} {
		if byID[name].Writes != writes {
			t.Errorf("%s writes %q, want %q", name, byID[name].Writes, writes)
		}
	}
	props := byID["build_exhibit_binder"].InputSchema["properties"].(map[string]any)
	ex := props["exhibits"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["path"].(map[string]any)
	if ex["description"] != fileRefDescription {
		t.Errorf("exhibits[].path: %v", ex)
	}
	merge := byID["merge_pdfs"].InputSchema["properties"].(map[string]any)["inputs"].(map[string]any)["items"].(map[string]any)
	if merge["description"] != fileRefDescription {
		t.Errorf("merge inputs: %v", merge)
	}
}

// The op lane offers every raio-serverd op an agent can call (docs/contracts/serverd.md);
// diagnostics_scrub_text stays the app's.
func TestAgentOpsAreTheServerdOps(t *testing.T) {
	serverdOps := []string{"page_count", "document_facts", "inspect_protection", "protect", "decrypt", "extract_pages", "merge",
		"insert_pages", "replace_page", "split_by_max_bytes", "repair", "linearize", "compress", "scrub_metadata", "bates_stamp",
		"page_numbers", "watermark", "sanitize", "normalize", "ocr", "redact_areas", "prepare_filing", "build_binder", "apply_edits",
		"status", "build_production_set", "batch_cleanup", "build_filing_packet", "read_production_continuation", "render_template"}
	var have []string
	for _, o := range agentOps {
		have = append(have, o.Name)
		v := o.view()
		if v.InputSchema["type"] != "object" {
			t.Errorf("%s schema: %v", o.Name, v.InputSchema)
		}
		if o.Matter == "required" {
			req, _ := v.InputSchema["required"].([]string)
			if !contains(req, fieldMatter) {
				t.Errorf("%s needs a matter but its schema doesn't require matter_id", o.Name)
			}
		}
	}
	sort.Strings(have)
	sort.Strings(serverdOps)
	if strings.Join(have, ",") != strings.Join(serverdOps, ",") {
		t.Fatalf("ops %v, want %v", have, serverdOps)
	}
	for _, name := range []string{"build_production_set", "batch_cleanup", "build_filing_packet", "build_binder", "split_by_max_bytes", "protect"} {
		if opByName(name).Matter != "required" {
			t.Errorf("%s publishes on a matter, so matter_id is required", name)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// File references are collected in order; a path field or a non-string file field is
// refused before anything runs.
func TestCollectRefs(t *testing.T) {
	args := map[string]any{"main": "m", "exhibits": []any{map[string]any{"path": "a", "label": "Exhibit A"}, map[string]any{"path": "b", "label": "Exhibit B"}}}
	var refs []string
	if err := collectRefs(args, "", &refs); err != nil {
		t.Fatal(err)
	}
	sort.Strings(refs)
	if strings.Join(refs, ",") != "a,b,m" {
		t.Fatalf("refs %v", refs)
	}
	for _, bad := range []map[string]any{
		{"input": "x", "output": "/tmp/out.pdf"},
		{"inputs": []any{"x"}, "outputDir": "/tmp"},
		{"input": map[string]any{"path": "x"}},
		{"inputs": []any{"x", float64(one)}},
		{"sources": []any{map[string]any{"path": "x", "outputPath": "/tmp/y"}}},
	} {
		var r []string
		if err := collectRefs(bad, "", &r); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	c := &toolCall{byRef: map[string]*agentSource{"a": {path: "/w/in/0/a.pdf"}, "b": {path: "/w/in/1/b.pdf"}, "m": {path: "/w/in/2/m.pdf"}}}
	out := c.withPaths(args).(map[string]any)
	raw, _ := json.Marshal(out)
	for _, p := range []string{"/w/in/0/a.pdf", "/w/in/1/b.pdf", "/w/in/2/m.pdf", "Exhibit B"} {
		if !strings.Contains(string(raw), p) {
			t.Errorf("staged args lack %s: %s", p, raw)
		}
	}
}

// No work folder path survives in a message.
func TestScrubText(t *testing.T) {
	s := bareServer(t)
	root := filepath.Clean(s.c.WorkRoot)
	msg := "Bates-stamped 2 file(s) with one continuous sequence into " + filepath.Join(root, "jobs", "j1", "out", "bates") + "."
	got := s.scrubText(msg)
	if strings.Contains(got, root) || !strings.HasSuffix(got, "into bates.") {
		t.Fatalf("scrubbed: %q", got)
	}
}

// Default output names come from the first source and the tool, or output_name.
func TestOutputNames(t *testing.T) {
	_, byID, err := agentTools()
	if err != nil {
		t.Fatal(err)
	}
	c := &toolCall{tool: byID["ocr_pdf"], sources: []*agentSource{{Name: "Sample v. Placeholder.pdf"}}}
	if got := c.outputFile(); got != "Sample v. Placeholder-ocr.pdf" {
		t.Errorf("ocr output %q", got)
	}
	c.outputName = "../Searchable copy"
	if got := c.outputFile(); got != "Searchable copy.pdf" {
		t.Errorf("named output %q", got)
	}
	p := &toolCall{tool: byID["build_production_set"]}
	if got := p.outputFolder(); got != "production" {
		t.Errorf("production folder %q", got)
	}
	sp := &toolCall{tool: byID["split_pdf"], sources: []*agentSource{{Name: "brief.pdf"}}}
	if got := sp.outputFolder(); got != "brief-parts" {
		t.Errorf("split folder %q", got)
	}
	cover := &toolCall{tool: byID["build_cover_page"]}
	if got := cover.outputFile(); got != "cover-page.pdf" {
		t.Errorf("cover output %q", got)
	}
}

// RaioPDF's package builders name the package's files relative to packageRoot; they
// resolve under it, and nothing else does (a path that leaves the package, an absolute
// one, a field that isn't a file of the package).
func TestPackagePathsResolveUnderThePackage(t *testing.T) {
	work := filepath.Join(string(filepath.Separator), "work", "jobs", "j1", "out")
	pkg := filepath.Join(work, "production")
	res := map[string]any{"packageRoot": pkg, "outputs": []any{"upload/VOL001/A0001.pdf", "../escape.pdf"},
		"indexPdf": "production-index.pdf", "combinedPdf": nil, "reportJson": "/elsewhere/report.json", "sourceFilename": "brief.pdf",
		"files": []any{map[string]any{"sourceFilename": "brief.pdf", "outputs": []any{"cleaned/brief.pdf"}}}}
	if got := packageRootIn(res, work); got != pkg {
		t.Fatalf("package root %q", got)
	}
	if got := packageRootIn(map[string]any{"packageRoot": "/other/place"}, work); got != work {
		t.Fatalf("a package root outside the output folder is used: %q", got)
	}
	m := absPackagePaths(res, pkg).(map[string]any)
	outs := m["outputs"].([]any)
	if outs[0] != filepath.Join(pkg, "upload", "VOL001", "A0001.pdf") || outs[1] != "../escape.pdf" {
		t.Errorf("outputs %v", outs)
	}
	if m["indexPdf"] != filepath.Join(pkg, "production-index.pdf") || m["combinedPdf"] != nil || m["reportJson"] != "/elsewhere/report.json" {
		t.Errorf("fields %v", m)
	}
	if m["sourceFilename"] != "brief.pdf" || m["packageRoot"] != pkg {
		t.Errorf("non-file fields changed: %v", m)
	}
	f := m["files"].([]any)[0].(map[string]any)
	if f["outputs"].([]any)[0] != filepath.Join(pkg, "cleaned", "brief.pdf") || f["sourceFilename"] != "brief.pdf" {
		t.Errorf("files[].outputs %v", f)
	}
}
