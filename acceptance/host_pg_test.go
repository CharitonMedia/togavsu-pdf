package acceptance

import (
	"archive/zip"
	"bytes"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// noSuchMatter is a matter id no firm has.
const noSuchMatter = "019b0000-0000-7000-8000-0000000000aa"

// Host commands with document ids for grants: short ones answer at once, and every path
// raio-serverd sees is inside the work folder.
func TestHostShortCommands(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	data := synthPDF(4, "Sample v. Placeholder")
	doc := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "four.pdf", data, false))["id"].(string)

	pc := k.want(k.call(staff, "POST", "/api/host/path_op_page_count", map[string]any{"grant": doc}), http.StatusOK).obj(t)
	if pc["pageCount"].(float64) != 4 {
		t.Fatalf("page count: %v", pc)
	}
	facts := k.want(k.call(staff, "POST", "/api/host/path_op_document_facts", map[string]any{"grant": doc}), http.StatusOK).obj(t)
	if int(facts["sizeBytes"].(float64)) != len(data) {
		t.Fatalf("facts: %v", facts)
	}
	st := k.want(k.call(staff, "POST", "/api/host/path_ops_status", map[string]any{}), http.StatusOK).obj(t)
	if st["toolchain"] == nil || st["filingSteps"] == nil {
		t.Fatalf("status: %v", st)
	}
	eng := k.want(k.call(staff, "POST", "/api/host/engine_start", map[string]any{}), http.StatusOK).obj(t)
	if eng["baseUrl"] != "/m/pdf/api/engine" || eng["authToken"] != "" || eng["disabled"] != false || eng["ocrToolchain"].(map[string]any)["available"] != true {
		t.Fatalf("engine_start: %v", eng)
	}
	if strings.Contains(string(mustJSON(t, eng)), k.fake.token) {
		t.Fatal("engine_start handed out raio-serverd's token")
	}
	k.want(k.call(staff, "POST", "/api/host/engine_stop", map[string]any{}), http.StatusOK)
	h := k.want(k.call(staff, "POST", "/api/host/hash_file_for_grant", map[string]any{"grant": doc}), http.StatusOK).obj(t)
	if len(h["sha256"].(string)) != 64 {
		t.Fatalf("hash: %v", h)
	}
	// Scrubbed diagnostics: the scrub runs in raio-serverd, and only the scrubbed text is kept.
	var scrubbed string
	k.want(k.call(staff, "POST", "/api/host/diagnostics_scrub_text", map[string]any{"text": "failed reading /var/lib/togavsu-pdf/docs/x for jordan@example.test"}), http.StatusOK).json(t, &scrubbed)
	if strings.Contains(scrubbed, "/var/lib") || strings.Contains(scrubbed, "jordan@") {
		t.Fatalf("scrub: %q", scrubbed)
	}
	k.want(k.call(staff, "POST", "/api/host/diagnostics_record_event", map[string]any{"event": map[string]any{"kind": "error", "message": "open failed for avery@example.test"}}), http.StatusOK)
	diag := k.want(k.as(coretest.Admin, "GET", "/api/diagnostics", nil), http.StatusOK)
	if !strings.Contains(string(diag.Body), "open failed") || strings.Contains(string(diag.Body), "avery@") || strings.Contains(string(diag.Body), k.work) {
		t.Fatalf("diagnostics: %s", diag.Body)
	}
	// Every path the engine received is inside the work folder; none came from the caller.
	k.fake.mu.Lock()
	refusals := k.fake.refusals
	k.fake.mu.Unlock()
	if refusals != 0 {
		t.Fatalf("the module sent %d paths outside the work root", refusals)
	}
	if !strings.Contains(k.fake.allBodies(), k.work) {
		t.Fatal("the engine got no work-folder paths")
	}
	// Release an output: only outputs go; a source document stays.
	out := k.want(k.call(staff, "POST", "/api/host/path_op_extract_pages?wait=true", map[string]any{"grant": doc, "pageIndexes": []int{0}}), http.StatusOK).obj(t)["outputGrant"].(string)
	k.want(k.call(staff, "POST", "/api/host/path_op_release_output", map[string]any{"grant": out}), http.StatusOK)
	k.want(k.call(staff, "GET", "/api/documents/"+out, nil), http.StatusNotFound)
	k.want(k.call(staff, "POST", "/api/host/path_op_release_output", map[string]any{"grant": doc}), http.StatusOK)
	k.want(k.call(staff, "GET", "/api/documents/"+doc, nil), http.StatusOK)
	// Merge takes a list of documents.
	other := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "two.pdf", synthPDF(2, "two"), false))["id"].(string)
	merged := k.want(k.call(staff, "POST", "/api/host/path_op_merge?wait=true", map[string]any{"inputGrants": []string{doc, other}}), http.StatusOK).obj(t)
	if merged["outputGrant"] == nil {
		t.Fatalf("merge: %v", merged)
	}
	if r := k.call(staff, "POST", "/api/host/path_op_merge?wait=true", map[string]any{"inputGrants": []any{doc, 7}}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a list with a non-id: %d", r.Code)
	}
}

// A production set publishes every output on the matter, attorney-only by default, plus
// one ZIP of the package; staff publish attorney-only outputs the same as attorneys.
func TestBuildersPublishOutputsOnTheMatter(t *testing.T) {
	k := installed(t)
	attorney := k.ctx(coretest.Attorney, "")
	a := k.open(attorney, k.seedPDF(coretest.Attorney, k.Open, "letter.pdf", synthPDF(1, "letter"), false))["id"].(string)
	b := k.open(attorney, k.seedPDF(coretest.Attorney, k.Open, "invoice.pdf", synthPDF(2, "invoice"), false))["id"].(string)
	args := map[string]any{"sources": []map[string]any{{"grant": a}, {"grant": b, "designation": "Confidential"}}, "outputDir": map[string]any{"matter_id": k.Open},
		"prefix": "SAMPLE", "includeFilenameInIndex": true, "includeIndex": true, "combinedPdf": false, "includeLoadFiles": false,
		"includeFilenameInPrivilegeLog": true}
	res := k.want(k.call(attorney, "POST", "/api/host/build_production_set?wait=true", args), http.StatusOK).obj(t)
	if res["nextNumber"].(float64) != 3 || res["fileCount"].(float64) != 2 {
		t.Fatalf("result: %v", res)
	}
	if strings.Contains(string(mustJSON(t, res)), k.work) {
		t.Fatalf("a path reached the caller: %v", res)
	}
	pkgZip := res["packageRoot"].(map[string]any)
	idx := res["indexLocation"].(map[string]any)
	if pkgZip["file_id"] == nil || !strings.HasSuffix(pkgZip["name"].(string), ".zip") || idx["name"] != "index.csv" || idx["document_id"] != nil {
		t.Fatalf("package root %v index %v", pkgZip, idx)
	}
	published := res["published"].([]any)
	var names []string
	for _, p := range published {
		m := p.(map[string]any)
		names = append(names, m["name"].(string))
		f := k.fileOf(m["file_id"].(string))
		if f["matter_id"] != k.Open || f["attorney_only"] != true {
			t.Errorf("%s: matter %v attorney-only %v", m["name"], f["matter_id"], f["attorney_only"])
		}
		if strings.HasSuffix(m["name"].(string), ".pdf") && m["document_id"] == nil {
			t.Errorf("%s has no document", m["name"])
		}
	}
	sort.Strings(names)
	want := []string{"SAMPLE0001.pdf", "SAMPLE0002.pdf", "index.csv", "loadfile.dat", "manifest.json", "privilege-log.csv"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("published %v, want %v", names, want)
	}
	// The ZIP is the package exactly as laid out.
	zf := k.fileOf(pkgZip["file_id"].(string))
	if zf["attorney_only"] != true {
		t.Error("the package ZIP isn't attorney-only")
	}
	vs := k.versionsOf(zf["id"].(string))
	raw := k.download(zf["id"].(string), vs[0]["id"].(string))
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var entries []string
	for _, f := range zr.File {
		entries = append(entries, f.Name)
	}
	sort.Strings(entries)
	if strings.Join(entries, ",") != "PROD001/VOL001/SAMPLE0001.pdf,PROD001/VOL001/SAMPLE0002.pdf,PROD001/index.csv,PROD001/loadfile.dat,PROD001/privilege-log.csv,PROD001/raio-manifest/manifest.json" {
		t.Fatalf("zip entries: %v", entries)
	}
	// The continuation reads the previous package from its ZIP.
	cont := k.want(k.call(attorney, "POST", "/api/host/read_production_continuation?wait=true", map[string]any{"file_id": zf["id"]}), http.StatusOK).obj(t)
	if cont["prefix"] != "SAMPLE" || cont["nextNumber"].(float64) != 3 {
		t.Fatalf("continuation: %v", cont)
	}
	// A production set continues from that package: continueFrom names its ZIP, and
	// raio-serverd gets the package folder.
	args["continueFrom"] = map[string]any{"file_id": zf["id"]}
	args["prefix"] = "SAMPLE"
	next := k.want(k.call(attorney, "POST", "/api/host/build_production_set?wait=true", args), http.StatusOK).obj(t)
	if c, _ := next["continuation"].(map[string]any); c == nil || c["priorLastBates"] != "SAMPLE0002" {
		t.Fatalf("continued production: %v", next["continuation"])
	}
	args["continueFrom"] = "PROD001"
	if r := k.call(attorney, "POST", "/api/host/build_production_set?wait=true", args); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("continueFrom that isn't a file id: %d %s", r.Code, r.Body)
	}
	delete(args, "continueFrom")
	// Staff publish attorney-only production outputs the same as attorneys.
	staff := k.ctx(coretest.Staff, "")
	s1 := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "staff.pdf", synthPDF(1, "staff"), false))["id"].(string)
	sargs := map[string]any{"sources": []map[string]any{{"grant": s1}}, "outputDir": map[string]any{"matter_id": k.Open}, "prefix": "S",
		"includeFilenameInIndex": true, "includeIndex": true, "combinedPdf": false, "includeLoadFiles": false, "includeFilenameInPrivilegeLog": true}
	staffRes := k.want(k.call(staff, "POST", "/api/host/build_production_set?wait=true", sargs), http.StatusOK).obj(t)
	for _, p := range staffRes["published"].([]any) {
		if k.fileOf(p.(map[string]any)["file_id"].(string))["attorney_only"] != true {
			t.Error("a staff production output wasn't attorney-only with the setting on")
		}
	}
	if z := k.fileOf(staffRes["package_zip"].(map[string]any)["file_id"].(string)); z["attorney_only"] != true {
		t.Error("the staff package ZIP isn't attorney-only")
	}
	// With the setting off, staff productions follow the sources' flag.
	k.setSetting(map[string]any{"production_attorney_only": false})
	res = k.want(k.call(staff, "POST", "/api/host/build_production_set?wait=true", sargs), http.StatusOK).obj(t)
	for _, p := range res["published"].([]any) {
		if k.fileOf(p.(map[string]any)["file_id"].(string))["attorney_only"] != false {
			t.Error("an output went attorney-only with the setting off")
		}
	}
	// Outputs onto a matter that doesn't exist, or with no matter.
	sargs["outputDir"] = map[string]any{"matter_id": noSuchMatter}
	if r := k.call(staff, "POST", "/api/host/build_production_set?wait=true", sargs); r.Code != http.StatusNotFound {
		t.Fatalf("outputs onto a matter that doesn't exist: %d", r.Code)
	}
	delete(sargs, "outputDir")
	if r := k.call(staff, "POST", "/api/host/build_production_set", sargs); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("no output matter: %d", r.Code)
	}
}

// Protect publishes the protected copy on the picked matter; the password reaches the
// engine and nothing else: no log, no record, no file.
func TestProtectNeverKeepsThePassword(t *testing.T) {
	k := installed(t)
	attorney := k.ctx(coretest.Attorney, "")
	doc := k.open(attorney, k.seedPDF(coretest.Attorney, k.Open, "settlement.pdf", synthPDF(1, "settlement"), false))["id"].(string)
	const password = "synthetic-Pa55word-for-tests"
	// The Tauri protect_to_target arguments, with the picker's target in place of its
	// target token.
	res := k.want(k.call(attorney, "POST", "/api/host/protect_to_target?wait=true", map[string]any{"inputGrant": doc,
		"target":       map[string]any{"matter_id": k.Open, "name": "settlement-protected"},
		"openPassword": password, "allowPrinting": true, "allowCopying": false}), http.StatusOK).obj(t)
	f := k.fileOf(res["file_id"].(string))
	if f["name"] != "settlement-protected.pdf" || f["matter_id"] != k.Open || res["fileGrant"] == nil || res["verification"] == nil {
		t.Fatalf("protected copy: %v %v", res, f)
	}
	if !strings.Contains(k.fake.allBodies(), password) {
		t.Fatal("the password never reached the engine")
	}
	if strings.Contains(k.logs.String(), password) {
		t.Fatal("the password is in the module log")
	}
	db := k.ModuleDB(pdf.ID)
	for _, q := range []string{`SELECT coalesce(string_agg(coalesce(result::text,'') || coalesce(error::text,'') || coalesce(progress::text,'') || name, ''), '') FROM jobs`,
		`SELECT coalesce(string_agg(value, ''), '') FROM prefs`, `SELECT coalesce(string_agg(name, ''), '') FROM workspace_documents`} {
		var all string
		if err := db.QueryRow(q).Scan(&all); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(all, password) {
			t.Fatalf("the password is stored: %s", q)
		}
	}
	for _, p := range k.workFiles() {
		b, _ := os.ReadFile(p)
		if bytes.Contains(b, []byte(password)) {
			t.Fatalf("the password is in %s", p)
		}
	}
	if r := k.call(attorney, "POST", "/api/host/protect_to_target", map[string]any{"inputGrant": doc, "openPassword": password, "allowPrinting": true, "allowCopying": true}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("protect with no target matter: %d", r.Code)
	}
}

// The engine proxy checks the viewer, strips the viewer's credentials and adds
// raio-serverd's own token on the loopback side.
func TestEngineProxy(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	r := k.call(staff, "POST", "/api/engine/api/v1/general/rotate-pdf?angle=90&context="+staff, []byte("%PDF-1.7 synthetic"), "Cookie", "session=synthetic")
	if r.Code != http.StatusOK {
		t.Fatalf("proxy: %d %s", r.Code, r.Body)
	}
	seen := r.obj(t)
	if seen["rest"] != "api/v1/general/rotate-pdf" || seen["method"] != "POST" || seen["body"] != "%PDF-1.7 synthetic" || seen["query"] != "angle=90" {
		t.Fatalf("the engine saw %v", seen)
	}
	if seen["context_header"] != "" || seen["cookie"] != "" || seen["authorization"] != "" {
		t.Fatalf("the viewer's credentials reached the engine: %v", seen)
	}
	k.want(k.call(staff, "POST", "/api/engine/local/ocr", []byte("%PDF-1.7")), http.StatusOK)
	if r := k.call("", "POST", "/api/engine/local/ocr", []byte("%PDF-1.7")); r.Code != http.StatusUnauthorized {
		t.Fatalf("the proxy with no viewer: %d", r.Code)
	}
}

// Court templates: the list passes through; a render is an unsaved document; Typst's
// error comes back in its own words.
func TestCourtTemplates(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	var list []map[string]any
	k.want(k.call(staff, "GET", "/api/templates", nil), http.StatusOK).json(t, &list)
	if len(list) != 1 || list[0]["name"] != "Supreme Court of Missouri" {
		t.Fatalf("templates: %v", list)
	}
	doc := k.want(k.call(staff, "POST", "/api/templates/render", map[string]any{"court": "eighth-circuit/missouri/state/supreme-court", "doctype": "opening-brief",
		"part": "caption", "fields": map[string]any{"case_number": "2026-0001", "appellant": "Avery Sample", "respondent": "Riley Placeholder"}, "matter_id": k.Open}), http.StatusCreated).obj(t)
	if doc["origin"] != "output" || doc["matter_id"] != k.Open || doc["name"] != "opening-brief caption.pdf" {
		t.Fatalf("rendered: %v", doc)
	}
	k.want(k.call(staff, "GET", "/api/documents/"+doc["id"].(string)+"/content", nil), http.StatusOK)
	r := k.call(staff, "POST", "/api/templates/render", map[string]any{"court": "no-such-court", "doctype": "x", "part": "cover"})
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(string(r.Body), "file not found") {
		t.Fatalf("a typst error: %d %s", r.Code, r.Body)
	}
	if r := k.call(staff, "POST", "/api/templates/render", map[string]any{"court": "c", "doctype": "x", "part": "middle"}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a bad part: %d", r.Code)
	}
	if r := k.call(staff, "POST", "/api/templates/render", map[string]any{"court": "c", "doctype": "x", "part": "cover", "matter_id": noSuchMatter}); r.Code != http.StatusNotFound {
		t.Fatalf("a render onto a matter that doesn't exist: %d", r.Code)
	}
}

// Settings: an admin saves them through the module (checked against the manifest), and
// the engine gets its new limits.
func TestSettings(t *testing.T) {
	k := installed(t)
	admin := k.ctx(coretest.Admin, "")
	got := k.want(k.call(admin, "GET", "/api/settings", nil), http.StatusOK).obj(t)["data"].([]any)
	if len(got) != 10 {
		t.Fatalf("settings: %v", got)
	}
	k.setSetting(map[string]any{"engine_max_heap_mb": 1024, "default_pack": "federal-test"})
	for _, s := range k.want(k.call(admin, "GET", "/api/settings", nil), http.StatusOK).obj(t)["data"].([]any) {
		m := s.(map[string]any)
		if m["key"] == "engine_max_heap_mb" && m["value"] != "1024" {
			t.Fatalf("heap: %v", m)
		}
	}
	k.fake.mu.Lock()
	configs := append([]map[string]int(nil), k.fake.configs...)
	k.fake.mu.Unlock()
	if len(configs) == 0 || configs[len(configs)-1]["engine_max_heap_mb"] != 1024 {
		t.Fatalf("the engine's limits: %v", configs)
	}
	for _, bad := range []map[string]any{{"max_parallel_jobs": 0}, {"max_parallel_jobs": "two"}, {"production_attorney_only": "maybe"}, {"no_such": 1}, {"default_pack": ""}, {}} {
		if r := k.call(admin, "PUT", "/api/settings", bad); r.Code != http.StatusUnprocessableEntity {
			t.Errorf("setting %v: %d %s", bad, r.Code, r.Body)
		}
	}
	if r := k.as(coretest.Attorney, "PUT", "/api/settings", map[string]any{"max_parallel_jobs": 3}); r.Code != http.StatusNotFound {
		t.Fatalf("an attorney saving settings: %d", r.Code)
	}
	// Every firm user's app reads the settings it needs.
	cfg := k.want(k.as(coretest.Staff, "GET", "/api/config", nil), http.StatusOK).obj(t)
	if cfg["default_pack"] != "federal-test" || cfg["large_doc_threshold_bytes"].(float64) != 50<<20 || cfg["ocr_languages"].([]any)[0] != "eng" || cfg["max_input_bytes"].(float64) != 500<<20 {
		t.Fatalf("app config: %v", cfg)
	}
	// The admin page saves through the same endpoint.
	r := k.form(coretest.Admin, admin, "/api/settings", map[string][]string{"_method": {"PUT"}, "max_parallel_jobs": {"3"}, "_return": {"/admin"}})
	if r.Code != http.StatusSeeOther {
		t.Fatalf("settings page: %d %s", r.Code, r.Body)
	}
	page := k.page(coretest.Admin, admin, "/admin")
	if !strings.Contains(page.Body, `value="3"`) {
		t.Fatalf("the settings page after save: %s", page.Body)
	}
}

// Binders and split parts are builder outputs (PRD section 4): each output is published as
// a core file on the matter the call names before the job succeeds, and comes back as
// {document_id, file_id, name}; RaioPDF writes no package for them, so there is no ZIP.
func TestBinderAndSplitPublishOnTheMatter(t *testing.T) {
	k := installed(t)
	attorney := k.ctx(coretest.Attorney, "")
	main := k.open(attorney, k.seedPDF(coretest.Attorney, k.Open, "motion.pdf", synthPDF(2, "motion"), false))["id"].(string)
	exhibit := k.open(attorney, k.seedPDF(coretest.Attorney, k.Open, "exhibit-a.pdf", synthPDF(1, "exhibit"), false))["id"].(string)
	checkPublished := func(pub map[string]any, wantName string, attorneyOnly bool) {
		t.Helper()
		if pub["name"] != wantName || pub["file_id"] == nil || pub["document_id"] == nil {
			t.Fatalf("published output: %v", pub)
		}
		f := k.fileOf(pub["file_id"].(string))
		if f["matter_id"] != k.Open || f["name"] != wantName || f["attorney_only"] != attorneyOnly {
			t.Fatalf("%s: %v", wantName, f)
		}
		// The document is a working copy of the published file, not an unsaved output.
		d := k.want(k.call(attorney, "GET", "/api/documents/"+pub["document_id"].(string), nil), http.StatusOK).obj(t)
		if d["file_id"] != pub["file_id"] || d["matter_id"] != k.Open {
			t.Fatalf("%s document: %v", wantName, d)
		}
	}

	binder := k.want(k.call(attorney, "POST", "/api/host/path_op_build_binder?wait=true", map[string]any{
		"grant": main, "exhibits": []map[string]any{{"kind": "grant", "grant": exhibit, "label": "A", "sizeBytes": 10, "pageCount": 1}},
		"options": map[string]any{"slipSheets": true}, "outputName": "binder.pdf", "outputDir": map[string]any{"matter_id": k.Open}}), http.StatusOK).obj(t)
	if strings.Contains(string(mustJSON(t, binder)), k.work) || binder["path"] != nil {
		t.Fatalf("a path reached the caller: %v", binder)
	}
	out := binder["output"].(map[string]any)
	checkPublished(out, "build_binder-out.pdf", false)
	if binder["outputGrant"] != out["document_id"] || len(binder["published"].([]any)) != 1 || binder["pageCount"] == nil || binder["package_zip"] != nil {
		t.Fatalf("binder result: %v", binder)
	}

	split := k.want(k.call(attorney, "POST", "/api/host/path_op_split_by_max_bytes?wait=true", map[string]any{
		"grant": main, "maxBytes": 100, "outputDir": map[string]any{"matter_id": k.Open}}), http.StatusOK).obj(t)
	parts := split["parts"].([]any)
	if len(parts) != 2 || len(split["published"].([]any)) != 2 || strings.Contains(string(mustJSON(t, split)), k.work) {
		t.Fatalf("split result: %v", split)
	}
	for i, p := range parts {
		part := p.(map[string]any)
		checkPublished(part["output"].(map[string]any), []string{"part-1.pdf", "part-2.pdf"}[i], false)
		if part["outputGrant"] != part["output"].(map[string]any)["document_id"] || part["pageIndexes"] == nil {
			t.Fatalf("part %d: %v", i, part)
		}
	}
	// The job's record says it succeeded with the published outputs.
	var jobs []map[string]any
	k.want(k.call(attorney, "GET", "/api/jobs?matter_id="+k.Open, nil), http.StatusOK).json(t, &jobs)
	if len(jobs) == 0 || jobs[0]["name"] != "path_op_split_by_max_bytes" || jobs[0]["status"] != "succeeded" {
		t.Fatalf("jobs: %v", jobs)
	}

	// Attorney-only sources make attorney-only outputs.
	sealed := k.open(attorney, k.seedPDF(coretest.Attorney, k.Open, "sealed.pdf", synthPDF(2, "sealed"), true))["id"].(string)
	res := k.want(k.call(attorney, "POST", "/api/host/path_op_split_by_max_bytes?wait=true", map[string]any{
		"grant": sealed, "maxBytes": 100, "outputDir": map[string]any{"matter_id": k.Open}}), http.StatusOK).obj(t)
	for _, p := range res["published"].([]any) {
		if k.fileOf(p.(map[string]any)["file_id"].(string))["attorney_only"] != true {
			t.Fatal("a part of an attorney-only file was published for everyone")
		}
	}

	// Failure paths: no matter, a matter the viewer can't see, and an output the engine
	// never wrote (the job fails, not succeeds with a hole). Nothing runs without a matter.
	before := len(k.fake.allBodies())
	if r := k.call(attorney, "POST", "/api/host/path_op_build_binder", map[string]any{"grant": main, "exhibits": []any{}, "outputName": "b.pdf"}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("binder with no matter: %d %s", r.Code, r.Body)
	}
	if len(k.fake.allBodies()) != before {
		t.Fatal("the binder ran with no matter for its output")
	}
	staff := k.ctx(coretest.Staff, "")
	mine := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "staff.pdf", synthPDF(2, "staff"), false))["id"].(string)
	if r := k.call(staff, "POST", "/api/host/path_op_split_by_max_bytes?wait=true", map[string]any{"grant": mine, "maxBytes": 100,
		"outputDir": map[string]any{"matter_id": noSuchMatter}}); r.Code != http.StatusNotFound {
		t.Fatalf("split onto a matter that doesn't exist: %d %s", r.Code, r.Body)
	}
	r := k.call(attorney, "POST", "/api/host/path_op_split_by_max_bytes?wait=true", map[string]any{"grant": main, "maxBytes": 100, "failPart": "yes",
		"outputDir": map[string]any{"matter_id": k.Open}})
	if r.Code != http.StatusUnprocessableEntity || !strings.Contains(string(r.Body), "OP_FAILED") {
		t.Fatalf("a part that was never written: %d %s", r.Code, r.Body)
	}
	k.want(k.call(attorney, "GET", "/api/jobs?matter_id="+k.Open, nil), http.StatusOK).json(t, &jobs)
	if jobs[0]["status"] != "failed" {
		t.Fatalf("the job with a missing part: %v", jobs[0])
	}
	// Other path ops still answer unsaved documents.
	ext := k.want(k.call(attorney, "POST", "/api/host/path_op_extract_pages?wait=true", map[string]any{"grant": main, "pageIndexes": []int{0}}), http.StatusOK).obj(t)
	d := k.want(k.call(attorney, "GET", "/api/documents/"+ext["outputGrant"].(string), nil), http.StatusOK).obj(t)
	if d["file_id"] != nil || ext["output"] != nil {
		t.Fatalf("an extract was published: %v %v", ext, d)
	}
}
