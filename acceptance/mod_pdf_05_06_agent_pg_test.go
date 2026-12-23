package acceptance

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// The agent API (PRD section 6): every MCP tool at /api/tools/{tool} and every engine op
// at /api/ops/{op}, with document or core file ids in and core file ids out, on the same
// checks a person gets.

const fileRef = "A PDF: the id of one of your open workspace documents, or a core file id you can open."

// fill makes the smallest value a schema accepts. File fields take refs in turn.
func fill(name string, sch map[string]any, ref func() string) any {
	if d, _ := sch["description"].(string); d == fileRef {
		return ref()
	}
	switch sch["type"] {
	case "string":
		switch name {
		case "prefix":
			return "SAMPLE"
		case "pack":
			return "testcounty-efiling"
		}
		return "Sample"
	case "integer", "number":
		switch name {
		case "degrees":
			return 90
		case "maxBytes":
			return 1 << 20
		}
		return 1
	case "boolean":
		return false
	case "array":
		items, _ := sch["items"].(map[string]any)
		if d, _ := items["description"].(string); d == fileRef {
			return []any{ref(), ref()}
		}
		return []any{fill(name, items, ref)}
	case "object":
		out := map[string]any{}
		props, _ := sch["properties"].(map[string]any)
		req, _ := sch["required"].([]any)
		for _, r := range req {
			n := r.(string)
			p, _ := props[n].(map[string]any)
			out[n] = fill(n, p, ref)
		}
		if name == "exhibits" {
			out["label"] = "Exhibit A"
		}
		return out
	}
	return "Sample"
}

// noWorkPaths fails when an answer carries a work folder path.
func (k *kit) noWorkPaths(what string, body []byte) {
	k.t.Helper()
	if bytes.Contains(body, []byte(k.work)) {
		k.t.Errorf("%s: a work folder path reached the caller: %s", what, body)
	}
}

// MOD-PDF-05: every one of the 28 MCP tools runs through /api/tools/{tool} with core file
// ids (or document ids) and answers RaioPDF's result fields with core file ids for
// outputs, published on the matter the call names.
func TestMODPDF05EveryToolRunsWithFileIDs(t *testing.T) {
	k := installed(t)
	k.setSetting(map[string]any{"default_pack": "testcounty-efiling"})
	attorney := k.ctx(coretest.Attorney, "")
	fileA := k.seedPDF(coretest.Attorney, k.Open, "Sample v. Placeholder.pdf", synthPDF(3, "Sample v. Placeholder"), false)
	fileB := k.seedPDF(coretest.Attorney, k.Open, "exhibit.pdf", synthPDF(1, "Exhibit"), false)
	docA := k.open(attorney, fileA)["id"].(string)

	var tools []map[string]any
	k.want(k.call(attorney, "GET", "/api/tools", nil), http.StatusOK).json(t, &tools)
	if len(tools) != 28 {
		t.Fatalf("%d tools, want 28", len(tools))
	}
	one := k.want(k.call(attorney, "GET", "/api/tools/ocr_pdf", nil), http.StatusOK).obj(t)
	if one["writes"] != "file" || one["input_schema"] == nil {
		t.Fatalf("ocr_pdf: %v", one)
	}
	if r := k.call(attorney, "GET", "/api/tools/no_such_tool", nil); r.Code != http.StatusNotFound || !strings.Contains(string(r.Body), "UNKNOWN_TOOL") {
		t.Fatalf("unknown tool: %d %s", r.Code, r.Body)
	}
	for i, tool := range tools {
		name := tool["name"].(string)
		refs := []string{fileA, fileB}
		if i%2 == 1 {
			refs = []string{docA, fileB}
		}
		n := 0
		ref := func() string { r := refs[n%len(refs)]; n++; return r }
		args := fill("", tool["input_schema"].(map[string]any), ref).(map[string]any)
		if name == "build_production_set" {
			args["sources"] = []any{map[string]any{"path": ref()}, map[string]any{"path": ref()}}
		}
		writes := tool["writes"].(string)
		if writes != "" {
			if args["matter_id"] != "Sample" {
				t.Fatalf("%s: matter_id isn't required", name)
			}
			args["matter_id"] = k.Open
		}
		r := k.call(attorney, "POST", "/api/tools/"+name+"?wait=true", args)
		if r.Code != http.StatusOK {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
			continue
		}
		k.noWorkPaths(name, r.Body)
		res := r.obj(t)
		if res["ok"] != true {
			t.Errorf("%s: %v", name, res)
		}
		if writes == "" {
			if res["published"] != nil {
				t.Errorf("%s reads only but published %v", name, res["published"])
			}
			continue
		}
		pub, _ := res["published"].([]any)
		if len(pub) == 0 {
			t.Errorf("%s published nothing: %v", name, res)
			continue
		}
		ids := map[string]bool{}
		for _, p := range pub {
			m := p.(map[string]any)
			f := k.fileOf(m["file_id"].(string))
			if f["matter_id"] != k.Open {
				t.Errorf("%s: %s is on %v", name, m["name"], f["matter_id"])
			}
			ids[m["file_id"].(string)] = true
		}
		switch writes {
		case "file":
			if !ids[asStr(res["output"])] {
				t.Errorf("%s: output %v isn't a published file id", name, res["output"])
			}
		case "files":
			outs, _ := res["outputs"].([]any)
			for _, o := range outs {
				if !ids[asStr(o)] {
					t.Errorf("%s: output %v isn't a published file id", name, o)
				}
			}
		case "package":
			// RaioPDF names a package's files relative to the package; every one of them
			// comes back as a published file id.
			refs := packageRefs(res)
			if len(refs) == 0 {
				t.Errorf("%s: no package outputs in %v", name, res)
			}
			for field, ref := range refs {
				if !ids[ref] {
					t.Errorf("%s: %s %q isn't a published file id", name, field, ref)
				}
			}
		}
		if writes == "package" {
			if z, _ := res["package_zip"].(map[string]any); z == nil || !strings.HasSuffix(asStr(z["name"]), ".zip") || res["packageRoot"] != z["file_id"] {
				t.Errorf("%s: package zip %v, packageRoot %v", name, res["package_zip"], res["packageRoot"])
			}
		}
	}
	// What reached the engine named only copies in the job folder, never a core id.
	if strings.Contains(k.fake.allBodies(), fileA) {
		t.Error("a core file id reached the engine as a path")
	}
}

func asStr(v any) string { s, _ := v.(string); return s }

// packageFileFields are the result fields in which RaioPDF's package builders name a
// file of the package (apps/mcp legal.ts, filing.ts and batchCleanup.ts, and the shell
// commands over them).
var packageFileFields = map[string]bool{"outputs": true, "indexPdf": true, "indexCsv": true, "indexLocation": true,
	"combinedPdf": true, "loadFileDat": true, "privilegeLogLocation": true, "manifestPdf": true, "packetJson": true,
	"reportPdf": true, "reportJson": true}

// packageRefs lists the values of a package result's file fields, at any depth (a batch
// cleanup's files[].outputs too), by where they are. A value that is an object (the host
// and op lanes' {document_id, file_id, name}) gives its file_id.
func packageRefs(x any) map[string]string {
	out := map[string]string{}
	var walk func(at string, v any)
	ref := func(at string, v any) {
		switch t := v.(type) {
		case string:
			out[at] = t
		case map[string]any:
			out[at] = asStr(t["file_id"])
		}
	}
	walk = func(at string, v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, val := range t {
				if k == "published" || k == "package_zip" {
					continue
				}
				if packageFileFields[k] {
					if list, ok := val.([]any); ok {
						for i, it := range list {
							ref(fmt.Sprintf("%s%s[%d]", at, k, i), it)
						}
					} else if val != nil {
						ref(at+k, val)
					}
					continue
				}
				walk(at+k+".", val)
			}
		case []any:
			for i, it := range t {
				walk(fmt.Sprintf("%s%d.", at, i), it)
			}
		}
	}
	walk("", x)
	return out
}

// Outputs are named after the source or output_name; a source path in the result comes
// back as the caller's own reference; the job answers 202 and streams like every job.
func TestToolOutputsAndJobs(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	file := k.seedPDF(coretest.Staff, k.Open, "Sample v. Placeholder.pdf", synthPDF(2, "Sample"), false)
	res := k.want(k.call(staff, "POST", "/api/tools/ocr_pdf?wait=true", map[string]any{"input": file, "matter_id": k.Open}), http.StatusOK).obj(t)
	pub := res["published"].([]any)[0].(map[string]any)
	if pub["name"] != "Sample v. Placeholder-ocr.pdf" || pub["document_id"] == nil {
		t.Fatalf("published %v", pub)
	}
	// The summary named the output and the source by path; both are names now.
	if s := asStr(res["summary"]); !strings.Contains(s, "Sample v. Placeholder") || strings.Contains(s, k.work) {
		t.Fatalf("summary %q", s)
	}
	// The working copy of the output feeds the next call.
	next := k.want(k.call(staff, "POST", "/api/tools/locate_text?wait=true", map[string]any{"input": pub["document_id"], "query": "Sample"}), http.StatusOK).obj(t)
	if next["input"] != pub["document_id"] {
		t.Fatalf("locate_text input %v, want the caller's reference %v", next["input"], pub["document_id"])
	}
	named := k.want(k.call(staff, "POST", "/api/tools/compress_pdf?wait=true", map[string]any{"input": file, "matter_id": k.Open, "output_name": "Smaller copy"}), http.StatusOK).obj(t)
	if f := k.fileOf(asStr(named["output"])); f["name"] != "Smaller copy.pdf" {
		t.Fatalf("output_name: %v", f["name"])
	}
	// Without ?wait the call answers 202 with a job id.
	r := k.want(k.call(staff, "POST", "/api/tools/pdf_page_count", map[string]any{"path": file}), http.StatusAccepted).obj(t)
	id := r["job_id"].(string)
	job, lines := k.finish(staff, id)
	if job["status"] != "succeeded" || job["kind"] != "tool" || job["name"] != "pdf_page_count" {
		t.Fatalf("job %v", job)
	}
	last := lines[len(lines)-1]
	if res, _ := last["result"].(map[string]any); res == nil || res["pageCount"].(float64) != 2 {
		t.Fatalf("events %v", lines)
	}
}

// Every refusal happens before anything runs, the same way the app's calls are refused.
func TestToolRefusals(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	attorney := k.ctx(coretest.Attorney, "")
	mine := k.seedPDF(coretest.Staff, k.Open, "mine.pdf", synthPDF(1, "mine"), false)
	theirs := k.open(attorney, k.seedPDF(coretest.Attorney, k.Open, "theirs.pdf", synthPDF(1, "theirs"), false))["id"].(string)
	attorneyOnly := k.seedPDF(coretest.Attorney, k.Open, "attorney-only.pdf", synthPDF(1, "privileged"), true)
	before := len(k.fake.allBodies())
	for what, c := range map[string]struct {
		args map[string]any
		code int
	}{
		"another user's document":       {map[string]any{"input": theirs, "matter_id": k.Open}, http.StatusNotFound},
		"outputs on an unknown matter":  {map[string]any{"input": mine, "matter_id": noSuchMatter}, http.StatusNotFound},
		"no output matter":              {map[string]any{"input": mine}, http.StatusUnprocessableEntity},
		"an output path":                {map[string]any{"input": mine, "matter_id": k.Open, "output": "/tmp/claude-pdf-out.pdf"}, http.StatusUnprocessableEntity},
		"a work folder path":            {map[string]any{"input": k.work + "/docs/x/document.pdf", "matter_id": k.Open}, http.StatusUnprocessableEntity},
		"a file field that isn't an id": {map[string]any{"input": []any{mine}, "matter_id": k.Open}, http.StatusUnprocessableEntity},
		"a file that doesn't exist":     {map[string]any{"input": "019b0000-0000-7000-8000-000000000000", "matter_id": k.Open}, http.StatusNotFound},
	} {
		r := k.call(staff, "POST", "/api/tools/compress_pdf?wait=true", c.args)
		if r.Code != c.code {
			t.Errorf("%s: %d, want %d: %s", what, r.Code, c.code, r.Body)
		}
		k.noWorkPaths(what, r.Body)
	}
	if after := len(k.fake.allBodies()); after != before {
		t.Fatalf("a refused call reached the engine: %s", k.fake.allBodies()[before:])
	}
	// Staff run tools on an attorney-only file the same as attorneys, and the output
	// keeps the attorney-only flag.
	aoOut := k.want(k.call(staff, "POST", "/api/tools/compress_pdf?wait=true", map[string]any{"input": attorneyOnly, "matter_id": k.Open}), http.StatusOK).obj(t)
	if k.fileOf(asStr(aoOut["output"]))["attorney_only"] != true {
		t.Fatalf("staff tool output lost attorney_only: %v", aoOut)
	}
	// Accountants and clients get 404 on the agent API like everywhere.
	for _, who := range []string{coretest.Accountant, coretest.ClientRole} {
		tok := k.ctx(who, "")
		for _, c := range [][2]string{{"GET", "/api/tools"}, {"GET", "/api/ops"}, {"POST", "/api/tools/pdf_page_count"}, {"POST", "/api/ops/status"}} {
			if r := k.call(tok, c[0], c[1], map[string]any{"path": mine}); r.Code != http.StatusNotFound {
				t.Errorf("%s %s %s: %d", who, c[0], c[1], r.Code)
			}
		}
	}
	// A failed tool (here, redaction that couldn't be verified) publishes nothing and
	// says why without a path.
	files := len(k.fileList(k.Open))
	r := k.call(staff, "POST", "/api/tools/redact_terms?wait=true", map[string]any{"input": mine, "matter_id": k.Open, "terms": []any{"FAILVERIFY"}})
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(string(r.Body), "VERIFY_FAILED") || !strings.Contains(string(r.Body), "mine.pdf") {
		t.Fatalf("failed redaction: %d %s", r.Code, r.Body)
	}
	k.noWorkPaths("failed redaction", r.Body)
	if n := len(k.fileList(k.Open)); n != files {
		t.Fatalf("a failed tool published %d files", n-files)
	}
}

// fileList lists a matter's files as the admin sees them in the module's picker.
func (k *kit) fileList(matter string) []map[string]any {
	k.t.Helper()
	var out []map[string]any
	k.want(k.as(coretest.Admin, "GET", "/api/matters/"+matter+"/files?type=all", nil), http.StatusOK).json(k.t, &out)
	return out
}

// A production set through the tool lane: attorney-only by default, a package ZIP, and
// a continuation from that ZIP's file id.
func TestProductionSetToolAndContinuation(t *testing.T) {
	k := installed(t)
	attorney := k.ctx(coretest.Attorney, "")
	a := k.seedPDF(coretest.Attorney, k.Open, "letter.pdf", synthPDF(1, "letter"), false)
	b := k.seedPDF(coretest.Attorney, k.Open, "invoice.pdf", synthPDF(2, "invoice"), false)
	res := k.want(k.call(attorney, "POST", "/api/tools/build_production_set?wait=true", map[string]any{
		"sources": []any{map[string]any{"path": a}, map[string]any{"path": b, "designation": "CONFIDENTIAL"}}, "prefix": "SAMPLE", "matter_id": k.Open}), http.StatusOK).obj(t)
	k.noWorkPaths("production", mustJSON(t, res))
	var names []string
	for _, p := range res["published"].([]any) {
		m := p.(map[string]any)
		names = append(names, m["name"].(string))
		if k.fileOf(m["file_id"].(string))["attorney_only"] != true {
			t.Errorf("%s isn't attorney-only", m["name"])
		}
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "SAMPLE0001.pdf,SAMPLE0002.pdf,draft-privilege-log.csv,manifest.json,production-index.csv,production-index.pdf,production.dat" {
		t.Fatalf("published %v", names)
	}
	// The package-relative fields are the published files' ids, by name.
	byID := map[string]string{}
	for _, p := range res["published"].([]any) {
		m := p.(map[string]any)
		byID[m["file_id"].(string)] = m["name"].(string)
	}
	for field, want := range map[string]string{"indexPdf": "production-index.pdf", "indexCsv": "production-index.csv",
		"loadFileDat": "production.dat", "privilegeLogLocation": "draft-privilege-log.csv"} {
		if got := byID[asStr(res[field])]; got != want {
			t.Errorf("%s is %v (%q), want the id of %s", field, res[field], got, want)
		}
	}
	if outs, _ := res["outputs"].([]any); len(outs) != 2 || byID[asStr(outs[0])] != "SAMPLE0001.pdf" || byID[asStr(outs[1])] != "SAMPLE0002.pdf" {
		t.Errorf("outputs %v", res["outputs"])
	}
	zipID := res["package_zip"].(map[string]any)["file_id"].(string)
	zf := k.fileOf(zipID)
	if zf["name"] != "production.zip" || zf["attorney_only"] != true {
		t.Fatalf("zip %v", zf)
	}
	raw := k.download(zipID, k.versionsOf(zipID)[0]["id"].(string))
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var entries []string
	for _, f := range zr.File {
		entries = append(entries, f.Name)
	}
	sort.Strings(entries)
	if strings.Join(entries, ",") != "production/draft-privilege-log.csv,production/production-index.csv,production/production-index.pdf,production/production.dat,production/raio-manifest/manifest.json,production/upload/VOL001/SAMPLE0001.pdf,production/upload/VOL001/SAMPLE0002.pdf" {
		t.Fatalf("zip entries %v", entries)
	}
	cont := k.want(k.call(attorney, "POST", "/api/tools/build_production_set?wait=true", map[string]any{
		"sources": []any{map[string]any{"path": a}}, "prefix": "SAMPLE", "start": 3, "continueFrom": zipID, "matter_id": k.Open, "output_name": "production-2"}), http.StatusOK).obj(t)
	if cont["nextNumber"].(float64) != 4 {
		t.Fatalf("continuation %v", cont)
	}
	// Staff publish attorney-only production outputs the same as attorneys.
	staff := k.ctx(coretest.Staff, "")
	s := k.seedPDF(coretest.Staff, k.Open, "staff.pdf", synthPDF(1, "staff"), false)
	staffProd := k.want(k.call(staff, "POST", "/api/tools/build_production_set?wait=true", map[string]any{"sources": []any{map[string]any{"path": s}}, "prefix": "S", "matter_id": k.Open}), http.StatusOK).obj(t)
	for _, p := range staffProd["published"].([]any) {
		if k.fileOf(p.(map[string]any)["file_id"].(string))["attorney_only"] != true {
			t.Errorf("staff production output isn't attorney-only: %v", p)
		}
	}
	if z := k.fileOf(staffProd["package_zip"].(map[string]any)["file_id"].(string)); z["attorney_only"] != true {
		t.Fatalf("staff production zip isn't attorney-only: %v", z)
	}
}

// Court packs with firm values and firm packs are passed into both the tool and op lanes
// with their firm values intact; with no pack named, the firm's default pack is used.
func TestFilingToolsAndOpsUseFirmPacks(t *testing.T) {
	k := installed(t)
	k.setSetting(map[string]any{"default_pack": "testcounty-efiling"})
	staff := k.ctx(coretest.Staff, "")
	file := k.seedPDF(coretest.Staff, k.Open, "brief.pdf", synthPDF(1, "brief"), false)
	res := k.want(k.call(staff, "POST", "/api/tools/prepare_for_filing?wait=true", map[string]any{"input": file}), http.StatusOK).obj(t)
	if res["pack"] != "testcounty-efiling" || res["firmPack"] != nil {
		t.Fatalf("default pack without firm values: %v", res)
	}
	if r := k.call(staff, "POST", "/api/tools/prepare_for_filing?wait=true", map[string]any{"input": file, "pack": "no-such-pack"}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown pack: %d %s", r.Code, r.Body)
	}
	// Callers cannot supply firmPack themselves.
	if r := k.call(staff, "POST", "/api/tools/prepare_for_filing?wait=true", map[string]any{"input": file, "firmPack": map[string]any{"id": "fake"}}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("caller-supplied firmPack on tool lane: %d %s", r.Code, r.Body)
	}
	if r := k.call(staff, "POST", "/api/ops/build_filing_packet?wait=true", map[string]any{
		"sources": []any{map[string]any{"grant": file}}, "selectedStepIds": []any{}, "matter_id": k.Open, "firmPack": map[string]any{"id": "fake"},
	}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("caller-supplied firmPack on op lane: %d %s", r.Code, r.Body)
	}

	// Admin changes a bundled pack value: both lanes forward firmPack to raio-serverd.
	k.want(k.as(coretest.Admin, "PUT", "/api/packs/testcounty-efiling/values", []map[string]any{{"pointer": "/maxFileBytes", "value": 8388608}}), http.StatusOK)
	prep := k.want(k.call(staff, "POST", "/api/tools/prepare_for_filing?wait=true", map[string]any{"input": file}), http.StatusOK).obj(t)
	fp, _ := prep["firmPack"].(map[string]any)
	if fp == nil || fp["id"] != "testcounty-efiling" || fp["source"] != "bundled" {
		t.Fatalf("prepare_for_filing missing firmPack: %v", prep)
	}
	vals, _ := fp["firm_values"].([]any)
	if len(vals) != 1 || vals[0].(map[string]any)["pointer"] != "/maxFileBytes" || vals[0].(map[string]any)["changed_by_name"] == "" {
		t.Fatalf("firmPack firm_values: %v", fp)
	}

	k.want(k.call(staff, "POST", "/api/tools/build_filing_packet?wait=true", map[string]any{
		"sources": []any{map[string]any{"path": file}}, "matter_id": k.Open,
	}), http.StatusOK)
	k.want(k.call(staff, "POST", "/api/tools/batch_cleanup?wait=true", map[string]any{
		"inputs": []any{file}, "packId": "testcounty-efiling", "matter_id": k.Open,
	}), http.StatusOK)
	k.want(k.call(staff, "POST", "/api/ops/build_filing_packet?wait=true", map[string]any{
		"sources": []any{map[string]any{"grant": file}}, "selectedStepIds": []any{"scrub-metadata"}, "matter_id": k.Open,
	}), http.StatusOK)
	k.want(k.call(staff, "POST", "/api/ops/batch_cleanup?wait=true", map[string]any{
		"inputGrants": []any{file}, "packId": "testcounty-efiling", "matter_id": k.Open,
		"operations": map[string]any{"ocrMode": "off", "compress": true, "sanitize": false,
			"scrubMetadata": true, "repair": false, "splitBySize": false, "splitSizeMb": 25, "normalizePages": false},
	}), http.StatusOK)

	// Admin creates a firm pack: tool and op lanes both run on it.
	k.want(k.as(coretest.Admin, "POST", "/api/packs", map[string]any{
		"from": "testcounty-efiling", "id": "testcounty-municipal", "name": "Testcounty Municipal",
	}), http.StatusCreated)
	firmPrep := k.want(k.call(staff, "POST", "/api/tools/prepare_for_filing?wait=true", map[string]any{
		"input": file, "pack": "testcounty-municipal",
	}), http.StatusOK).obj(t)
	ffp, _ := firmPrep["firmPack"].(map[string]any)
	if ffp == nil || ffp["id"] != "testcounty-municipal" || ffp["source"] != "firm" {
		t.Fatalf("firm pack prepare_for_filing: %v", firmPrep)
	}
	k.want(k.call(staff, "POST", "/api/ops/build_filing_packet?wait=true", map[string]any{
		"sources": []any{map[string]any{"grant": file}}, "pack": "testcounty-municipal", "selectedStepIds": []any{"scrub-metadata"}, "matter_id": k.Open,
	}), http.StatusOK)
	if !strings.Contains(k.fake.allBodies(), `"testcounty-municipal"`) || !strings.Contains(k.fake.allBodies(), `"firmPack"`) {
		t.Fatalf("firmPack did not reach raio-serverd")
	}
}

// MOD-PDF-06: every op runs through /api/ops/{op} with document or file ids; outputs are
// published on matter_id, or come back as unsaved documents without one.
func TestMODPDF06EveryOpRuns(t *testing.T) {
	k := installed(t)
	attorney := k.ctx(coretest.Attorney, "")
	file := k.seedPDF(coretest.Attorney, k.Open, "motion.pdf", synthPDF(2, "Motion"), false)
	other := k.seedPDF(coretest.Attorney, k.Open, "exhibit.pdf", synthPDF(1, "Exhibit"), false)
	doc := k.open(attorney, file)["id"].(string)
	var ops []map[string]any
	k.want(k.call(attorney, "GET", "/api/ops", nil), http.StatusOK).json(t, &ops)
	if len(ops) != 33 {
		t.Fatalf("%d ops", len(ops))
	}
	special := map[string]map[string]any{
		"protect":              {"inputGrant": doc, "openPassword": "synthetic-Pa55word-for-tests", "allowPrinting": true},
		"merge":                {"inputGrants": []any{file, other}},
		"insert_pages":         {"grant": doc, "insertGrant": other, "atIndex": 1},
		"replace_page":         {"grant": file, "replacementGrant": other, "pageIndex": 0},
		"build_binder":         {"grant": doc, "exhibits": []any{map[string]any{"kind": "grant", "grant": other, "label": "Exhibit A"}}},
		"build_production_set": {"sources": []any{map[string]any{"grant": file}}, "prefix": "SAMPLE"},
		// Every cleanup step, as the schema requires.
		"batch_cleanup": {"inputGrants": []any{file}, "operations": map[string]any{"ocrMode": "off", "compress": true, "sanitize": false,
			"scrubMetadata": true, "repair": false, "splitBySize": false, "splitSizeMb": 25, "normalizePages": false}},
		"build_filing_packet":  {"sources": []any{map[string]any{"grant": doc}}, "pack": "testcounty-efiling", "selectedStepIds": []any{"scrub-metadata"}},
		"apply_edits":          {"grant": doc, "payload": map[string]any{"edits": []any{map[string]any{"type": "text"}}}},
		"pdfa_convert":         {"grant": file, "flavor": "pdfa-2b"},
		"replace_text":         {"grant": file, "operations": []any{map[string]any{"find": "Motion", "replace": "Brief"}}},
		"table_of_authorities": {"grant": file, "entries": []any{map[string]any{"kind": "case", "citation": "Marbury v. Madison, 5 U.S. 137 (1803)", "pages": []any{1}}}},
		"render_template":      {"court": "eighth-circuit/missouri/state/supreme-court", "doctype": "opening-brief", "part": "caption", "fields": map[string]any{"case_number": "2026-0001"}},
	}
	var zipID string
	for i, op := range ops {
		name := op["name"].(string)
		args, ok := special[name]
		if !ok {
			args = map[string]any{}
			g := file
			if i%2 == 1 {
				g = doc
			}
			for _, r := range asList(op["input_schema"].(map[string]any)["required"]) {
				switch r {
				case "grant":
					args["grant"] = g
				case "matter_id":
				case "pageIndexes":
					args[r] = []any{0}
				case "maxBytes":
					args[r] = 1 << 20
				case "password":
					args[r] = "synthetic"
				case "file_id":
					args[r] = zipID
				default:
					args[r] = map[string]any{}
				}
			}
			if name == "redact_areas" {
				args["areas"] = []any{map[string]any{"pageIndex": 0, "x": 10, "y": 10, "w": 50, "h": 20}}
			}
		}
		if op["matter"] == "required" {
			args["matter_id"] = k.Open
		}
		if name == "read_production_continuation" {
			if zipID == "" {
				t.Fatal("no production package to continue from yet")
			}
			args["file_id"] = zipID
		}
		r := k.call(attorney, "POST", "/api/ops/"+name+"?wait=true", args)
		want := http.StatusOK
		if name == "render_template" {
			want = http.StatusCreated
		}
		if r.Code != want {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
			continue
		}
		k.noWorkPaths(name, r.Body)
		res := r.obj(t)
		if name == "build_production_set" {
			zipID = res["package_zip"].(map[string]any)["file_id"].(string)
		}
		if op["matter"] == "required" && res["published"] == nil && res["file_id"] == nil {
			t.Errorf("%s published nothing: %v", name, res)
		}
		switch name {
		case "build_production_set", "batch_cleanup", "build_filing_packet":
			// The package's files, named relative to the package, come back as the
			// published outputs.
			ids := map[string]bool{}
			for _, p := range asAnyList(res["published"]) {
				ids[asStr(p.(map[string]any)["file_id"])] = true
			}
			refs := packageRefs(res)
			if len(refs) < 2 {
				t.Errorf("%s: package outputs %v", name, refs)
			}
			for field, ref := range refs {
				if !ids[ref] {
					t.Errorf("%s: %s %q isn't a published output", name, field, ref)
				}
			}
		}
	}
	// A path op with no matter answers an unsaved document; with one it publishes.
	unsaved := k.want(k.call(attorney, "POST", "/api/ops/compress?wait=true", map[string]any{"grant": file}), http.StatusOK).obj(t)
	d := k.want(k.call(attorney, "GET", "/api/documents/"+asStr(unsaved["outputGrant"]), nil), http.StatusOK).obj(t)
	if d["origin"] != "output" || d["file_id"] != nil {
		t.Fatalf("unsaved output %v", d)
	}
	pub := k.want(k.call(attorney, "POST", "/api/ops/compress?wait=true", map[string]any{"grant": file, "matter_id": k.Open}), http.StatusOK).obj(t)
	out := pub["output"].(map[string]any)
	if f := k.fileOf(out["file_id"].(string)); f["matter_id"] != k.Open {
		t.Fatalf("published output on %v", f["matter_id"])
	}
	// The job is recorded as an op job.
	r := k.want(k.call(attorney, "POST", "/api/ops/repair", map[string]any{"grant": doc}), http.StatusAccepted).obj(t)
	job, _ := k.finish(attorney, r["job_id"].(string))
	if job["kind"] != "op" || job["status"] != "succeeded" {
		t.Fatalf("op job %v", job)
	}
	// A production set continues from the previous package, by its ZIP's file id, as the
	// host command does: raio-serverd gets the package folder.
	cont := k.want(k.call(attorney, "POST", "/api/ops/build_production_set?wait=true", map[string]any{
		"sources": []any{map[string]any{"grant": file}}, "prefix": "SAMPLE", "continueFrom": map[string]any{"file_id": zipID}, "matter_id": k.Open}), http.StatusOK).obj(t)
	if c, _ := cont["continuation"].(map[string]any); c["priorLastBates"] != "SAMPLE0001" {
		t.Errorf("continued production: %v", cont["continuation"])
	}
	// An op on a core file reads its saved version, never the viewer's autosaved work in
	// a working copy of it, and leaves that work as it was.
	k.want(k.call(attorney, "PUT", "/api/documents/"+doc+"/working", synthPDF(5, "Unsaved")), http.StatusOK)
	if pc := k.want(k.call(attorney, "POST", "/api/ops/page_count", map[string]any{"grant": file}), http.StatusOK).obj(t); pc["pageCount"] != float64(2) {
		t.Errorf("page count of the saved file: %v", pc)
	}
	if d := k.want(k.call(attorney, "GET", "/api/documents/"+doc, nil), http.StatusOK).obj(t); d["dirty"] != true || d["size"] != float64(len(synthPDF(5, "Unsaved"))) {
		t.Errorf("the autosaved working copy changed: %v", d)
	}
	// Refusals.
	staff := k.ctx(coretest.Staff, "")
	for what, c := range map[string]struct {
		op   string
		args map[string]any
		code int
	}{
		"an unknown op":            {"no_such_op", map[string]any{}, http.StatusNotFound},
		"another user's document":  {"compress", map[string]any{"grant": doc}, http.StatusNotFound},
		"a builder with no matter": {"build_binder", map[string]any{"grant": file}, http.StatusUnprocessableEntity},
		"an output location":       {"compress", map[string]any{"grant": file, "output_dir": "/tmp"}, http.StatusUnprocessableEntity},
		"a work folder path":       {"compress", map[string]any{"grant": k.work + "/docs/x/document.pdf"}, http.StatusUnprocessableEntity},
		"replace_text missing ops": {"replace_text", map[string]any{"grant": file}, http.StatusUnprocessableEntity},
	} {
		if r := k.call(staff, "POST", "/api/ops/"+c.op+"?wait=true", c.args); r.Code != c.code {
			t.Errorf("%s: %d, want %d: %s", what, r.Code, c.code, r.Body)
		}
	}
}

func asAnyList(v any) []any { l, _ := v.([]any); return l }

func asList(v any) []string {
	var out []string
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			out = append(out, x.(string))
		}
	}
	return out
}

// Protect through the op lane: the password reaches the engine and nothing else.
func TestMODPDF06ProtectNeverKeepsThePassword(t *testing.T) {
	k := installed(t)
	attorney := k.ctx(coretest.Attorney, "")
	file := k.seedPDF(coretest.Attorney, k.Open, "settlement.pdf", synthPDF(1, "settlement"), false)
	const password = "synthetic-Pa55word-op-lane"
	res := k.want(k.call(attorney, "POST", "/api/ops/protect?wait=true", map[string]any{"inputGrant": file, "openPassword": password,
		"matter_id": k.Open, "output_name": "settlement-protected"}), http.StatusOK).obj(t)
	if f := k.fileOf(asStr(res["file_id"])); f["name"] != "settlement-protected.pdf" || f["matter_id"] != k.Open {
		t.Fatalf("protected copy %v", f)
	}
	if !strings.Contains(k.fake.allBodies(), password) {
		t.Fatal("the password never reached the engine")
	}
	if strings.Contains(k.logs.String(), password) {
		t.Fatal("the password is in the module log")
	}
	db := k.ModuleDB(pdf.ID)
	var all string
	if err := db.QueryRow(`SELECT coalesce(string_agg(coalesce(result::text,'') || coalesce(error::text,'') || coalesce(progress::text,'') || name, ''), '') FROM jobs`).Scan(&all); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(all, password) {
		t.Fatal("the password is stored in a job record")
	}
	for _, p := range k.workFiles() {
		b, _ := os.ReadFile(p)
		if bytes.Contains(b, []byte(password)) {
			t.Fatalf("the password is in %s", p)
		}
	}
	if r := k.call(attorney, "POST", "/api/ops/protect", map[string]any{"inputGrant": file, "openPassword": password}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("protect with no matter: %d", r.Code)
	}
}

// An op that names a core file opens a working copy of it before its job is queued, and
// render_template writes its document at once: while the module is quiet for a backup,
// neither writes a file or a row until the backup resumes.
func TestOpsHoldTheirOwnWritesWhileQuiet(t *testing.T) {
	k := installed(t)
	attorney := k.ctx(coretest.Attorney, "")
	file := k.seedPDF(coretest.Attorney, k.Open, "motion.pdf", synthPDF(2, "Motion"), false)
	db := k.ModuleDB(pdf.ID)
	docs := func() int {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM workspace_documents`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	q := k.server().Quiescer()
	for what, c := range map[string]struct {
		op   string
		args map[string]any
		code int
	}{
		"a short op on a core file":   {"page_count", map[string]any{"grant": file}, http.StatusOK},
		"a job op on a core file":     {"compress", map[string]any{"grant": file}, http.StatusOK},
		"a builder on a core file":    {"build_binder", map[string]any{"grant": file, "exhibits": []any{map[string]any{"kind": "grant", "grant": file, "label": "Exhibit A"}}, "matter_id": k.Open}, http.StatusOK},
		"a production on a core file": {"build_production_set", map[string]any{"sources": []any{map[string]any{"grant": file}}, "prefix": "SAMPLE", "matter_id": k.Open}, http.StatusOK},
		"render_template": {"render_template", map[string]any{"court": "eighth-circuit/missouri/state/supreme-court", "doctype": "opening-brief",
			"part": "caption", "fields": map[string]any{"case_number": "2026-0001"}}, http.StatusCreated},
	} {
		beforeDocs, beforeFiles := docs(), len(k.workFiles())
		if err := q.Quiesce(t.Context()); err != nil {
			t.Fatal(err)
		}
		answered := make(chan resp, 1)
		go func() { answered <- k.call(attorney, "POST", "/api/ops/"+c.op+"?wait=true", c.args) }()
		select {
		case r := <-answered:
			q.Resume()
			t.Fatalf("%s answered while quiet: %d %s", what, r.Code, r.Body)
		case <-time.After(200 * time.Millisecond):
		}
		if n, f := docs(), len(k.workFiles()); n != beforeDocs || f != beforeFiles {
			q.Resume()
			t.Fatalf("%s wrote while quiet: %d documents (was %d), %d work files (was %d)", what, n, beforeDocs, f, beforeFiles)
		}
		q.Resume()
		if r := <-answered; r.Code != c.code {
			t.Fatalf("%s after the backup: %d %s", what, r.Code, r.Body)
		}
		if docs() <= beforeDocs {
			t.Fatalf("%s made no document after the backup", what)
		}
	}
}
