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

	"github.com/CharitonMedia/togavsu-pdf/internal/opargs"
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
	// A Windows checkout with core.autocrlf converts the file's line endings; git
	// stores and compares LF, so compare the content after normalizing them.
	got = bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n"))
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
		entry, ok := paths[rt.Path][strings.ToLower(rt.Method)].(map[string]any)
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

// D04: the document advertises the module's own paths, without the /m/pdf prefix, and
// "servers" carries the prefix. The core serves the module at /m/pdf, strips one copy
// of that prefix before forwarding, and adds the prefix itself when it calls a module
// tool as an agent, so a path that already carried the prefix would be doubled and the
// module's router would answer a bare 404. Each advertised method and path is one the
// router serves, and server plus path is the public address.
func TestOpenAPIDocumentAdvertisesModuleRelativePaths(t *testing.T) {
	s := bareServer(t)
	doc := s.openapiDoc()
	servers, _ := doc["servers"].([]map[string]any)
	if len(servers) != 1 || servers[0]["url"] != prefix {
		t.Fatalf("servers %v, want one entry %q", doc["servers"], prefix)
	}
	paths := doc["paths"].(map[string]map[string]any)
	// The router's own method and path per operationId.
	routed := map[string][2]string{}
	for _, rt := range s.routes() {
		if rt.Op != "" {
			routed[rt.Op] = [2]string{strings.ToLower(rt.Method), rt.Path}
		}
	}
	// The twelve agent reads the master repair report saw bare 404s on.
	reads := []string{"getAppConfig", "getDiagnostics", "getPrefs", "getSettings", "listDocuments",
		"listFirmPrefs", "listJobs", "listMatters", "listOps", "listPacks", "listTemplates", "listTools"}
	for id, op := range routed {
		entry, ok := paths[op[1]][op[0]].(map[string]any)
		if !ok || entry["operationId"] != id {
			continue // TestEveryAPIRouteHasAnOpenAPIEntry reports the miss
		}
		if strings.HasPrefix(op[1], prefix) {
			t.Errorf("%s is advertised at %s, which doubles the module prefix the core adds", id, op[1])
		}
	}
	for _, id := range reads {
		op, ok := routed[id]
		if !ok {
			t.Errorf("no route for %s", id)
			continue
		}
		entry, ok := paths[op[1]][op[0]].(map[string]any)
		if !ok || entry["operationId"] != id {
			t.Errorf("%s is not advertised at its route %s %s", id, op[0], op[1])
			continue
		}
		if op[0] != "get" {
			t.Errorf("%s is advertised as %s, want GET", id, op[0])
		}
		if got := prefix + op[1]; !strings.HasPrefix(got, "/m/pdf/api/") {
			t.Errorf("%s public address %s is outside /m/pdf/api/", id, got)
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

// The op lane offers every op raio-serverd's ops.rs lists (OPS, read from the source so
// the two can't drift); diagnostics_scrub_text stays the app's. op-args.json lists the
// same ops.
func TestAgentOpsAreTheServerdOps(t *testing.T) {
	serverdOps, err := opargs.SourceOps()
	if err != nil {
		t.Fatal(err)
	}
	table, err := opargs.Load()
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(serverdOps)
	if strings.Join(table.Names(), ",") != strings.Join(serverdOps, ",") {
		t.Fatalf("op-args.json lists %v, ops.rs %v", table.Names(), serverdOps)
	}
	var want []string
	for _, name := range serverdOps {
		if name != "diagnostics_scrub_text" {
			want = append(want, name)
		}
	}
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
	if strings.Join(have, ",") != strings.Join(want, ",") {
		t.Fatalf("ops %v, want %v", have, want)
	}
	for _, name := range []string{"build_production_set", "batch_cleanup", "build_filing_packet", "build_binder", "split_by_max_bytes", "protect"} {
		if opByName(name).Matter != "required" {
			t.Errorf("%s publishes on a matter, so matter_id is required", name)
		}
	}
}

// sampleArgs is the smallest call an agent's schema allows: every required argument,
// at every depth the op describes, with a value of its type.
func sampleArgs(spec []opArg) map[string]any {
	out := map[string]any{}
	for _, a := range spec {
		if !a.Req {
			continue
		}
		switch a.Type {
		case "file", "string":
			out[a.Name] = "x"
		case "files", "strings":
			out[a.Name] = []any{"x"}
		case "integer":
			out[a.Name] = float64(1)
		case "number":
			out[a.Name] = 1.5
		case "boolean":
			out[a.Name] = true
		case "integers":
			out[a.Name] = []any{float64(0)}
		case "object":
			out[a.Name] = sampleArgs(a.Items)
		case "grants":
			out[a.Name] = []any{sampleArgs(a.Items)}
		default:
			out[a.Name] = []any{}
		}
	}
	return out
}

// Every op's schema holds to what raio-serverd parses (raio/apps/serverd/op-args.json,
// which raio-serverd's tests hold to its Rust argument structs): the smallest call an
// agent's schema allows, with the module's defaults and the output folder it adds,
// carries every argument raio-serverd requires, and every argument the schema names is
// one raio-serverd takes.
func TestAgentOpSchemasMatchWhatServerdParses(t *testing.T) {
	table, err := opargs.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range agentOps {
		args := sampleArgs(o.Args)
		withDefaults(args, o.Args)
		spec := o.Args
		for _, a := range o.Args {
			if _, ok := args[a.Name]; !ok && a.Filled {
				args[a.Name] = "filled by the module"
			}
		}
		if o.Name == "read_production_continuation" {
			// The module downloads the package and names its folder.
			args, spec = map[string]any{"directoryGrant": "x"}, nil
		}
		if o.Matter != "" || o.Name == "render_template" {
			args["output_dir"] = "x"
		}
		if err := table.Check(o.Name, args); err != nil {
			t.Errorf("%s: the smallest call an agent can make isn't one raio-serverd takes: %v", o.Name, err)
		}
		checkNames(t, o.Name, table.Ops[o.Name], spec, "")
	}
}

func checkNames(t *testing.T, op string, entry opargs.Op, spec []opArg, path string) {
	t.Helper()
	required, optional := entry.Keys(path)
	for _, a := range spec {
		name := a.Name
		if path != "" {
			name = path + "." + a.Name
		}
		if !required[a.Name] && !optional[a.Name] {
			t.Errorf("%s: the schema names %s, which raio-serverd doesn't take", op, name)
		}
		if a.Req && (a.Default != nil || a.Filled) {
			t.Errorf("%s: %s is required and has a default", op, name)
		}
		if required[a.Name] && !a.Req && a.Default == nil && !a.Filled {
			t.Errorf("%s: raio-serverd requires %s, but the schema neither requires it nor gives it a default", op, name)
		}
		if len(a.Items) > zero {
			checkNames(t, op, entry, a.Items, name)
		}
	}
}

// withDefaults fills what a call left out, at every depth, and never changes what it sent.
func TestOpDefaults(t *testing.T) {
	op := opByName("build_binder")
	args := map[string]any{"exhibits": []any{map[string]any{"grant": "a", "label": "A"}, map[string]any{"kind": "grant", "grant": "b", "label": "B"}},
		"outputName": "mine.pdf"}
	withDefaults(args, op.Args)
	ex := args["exhibits"].([]any)
	if ex[0].(map[string]any)["kind"] != "grant" || args["outputName"] != "mine.pdf" {
		t.Fatalf("defaults: %v", args)
	}
	if opt, _ := args["options"].(map[string]any); opt == nil || opt["slipSheets"] != false {
		t.Fatalf("binder options: %v", args["options"])
	}
	args["options"].(map[string]any)["slipSheets"] = true
	again := map[string]any{"exhibits": []any{}}
	withDefaults(again, op.Args)
	if again["options"].(map[string]any)["slipSheets"] != false {
		t.Fatal("a call changed the default another call gets")
	}
	p := map[string]any{"inputGrant": "a", "openPassword": "secret"}
	withDefaults(p, opByName("protect").Args)
	if p["allowPrinting"] != true || p["allowCopying"] != true {
		t.Fatalf("protect: %v", p)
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

func TestCreatedResponseContract(t *testing.T) {
	paths := bareServer(t).openapiDoc()["paths"].(map[string]map[string]any)
	for _, p := range []string{"/api/documents", "/api/templates/render", "/api/ops/{op}"} {
		r := paths[p]["post"].(map[string]any)["responses"].(map[string]any)
		if r["201"] == nil {
			t.Fatalf("%s: %v", p, r)
		}
		if p == "/api/templates/render" && r["200"] != nil {
			t.Fatal("render advertises 200")
		}
	}
}
