package acceptance

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// Autosave (docs/contracts/host-api.md, Documents): the app keeps unsaved work on the
// server because the module frame can't show a leave-page prompt. New bytes go into the
// working copy without a version; pending edits go into the draft; opening the same file
// version again brings both back; Save and Save As clear the draft.
func TestAutosaveKeepsUnsavedWorkUntilSave(t *testing.T) {
	k := installed(t)
	data := synthPDF(2, "Sample v. Placeholder")
	file := k.seedPDF(coretest.Staff, k.Open, "motion.pdf", data, false)
	staff := k.ctx(coretest.Staff, "")
	doc := k.open(staff, file)
	id := doc["id"].(string)
	if doc["has_draft"] != false || doc["dirty"] != false {
		t.Fatalf("a new document: %v", doc)
	}

	// No draft yet.
	got := k.want(k.call(staff, "GET", "/api/documents/"+id+"/draft", nil), http.StatusOK).obj(t)
	if got["draft"] != nil || got["updated_at"] != nil {
		t.Fatalf("empty draft: %v", got)
	}
	// A draft is any JSON, kept as it came.
	draft := map[string]any{"version": 1, "pendingEdits": []any{map[string]any{"id": "edit-1", "kind": "comment", "text": "Check with Avery Sample"}}}
	put := k.want(k.call(staff, "PUT", "/api/documents/"+id+"/draft", draft), http.StatusOK).obj(t)
	if put["has_draft"] != true || put["updated_at"] == nil {
		t.Fatalf("put draft: %v", put)
	}
	got = k.want(k.call(staff, "GET", "/api/documents/"+id+"/draft", nil), http.StatusOK).obj(t)
	if string(mustJSON(t, got["draft"])) != string(mustJSON(t, draft)) {
		t.Fatalf("draft read back: %v", got["draft"])
	}
	if d := k.want(k.call(staff, "GET", "/api/documents/"+id, nil), http.StatusOK).obj(t); d["has_draft"] != true {
		t.Fatalf("document with a draft: %v", d)
	}
	// Not JSON, or empty: refused.
	if r := k.call(staff, "PUT", "/api/documents/"+id+"/draft", []byte("not json"), "Content-Type", "application/json"); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("a draft that isn't JSON: %d %s", r.Code, r.Body)
	}

	// New bytes go into the working copy, with no new version of the core file.
	changed := synthPDF(3, "Sample v. Placeholder, page added")
	w := k.want(k.call(staff, "PUT", "/api/documents/"+id+"/working", changed), http.StatusOK).obj(t)
	if w["dirty"] != true || int(w["size"].(float64)) != len(changed) {
		t.Fatalf("working copy: %v", w)
	}
	if r := k.want(k.call(staff, "GET", "/api/documents/"+id+"/content", nil), http.StatusOK); !bytes.Equal(r.Body, changed) {
		t.Fatal("the working copy doesn't hold the autosaved bytes")
	}
	if n := len(k.versionsOf(file)); n != 1 {
		t.Fatalf("autosave wrote a version: %d versions", n)
	}
	// Bytes that hold the draft's edits replace the draft in the same request.
	k.want(k.call(staff, "PUT", "/api/documents/"+id+"/draft", draft), http.StatusOK)
	applied := synthPDF(3, "Sample v. Placeholder, edits applied")
	if w := k.want(k.call(staff, "PUT", "/api/documents/"+id+"/working?drop_draft=1", applied), http.StatusOK).obj(t); w["has_draft"] != false || w["dirty"] != true {
		t.Fatalf("working copy with drop_draft: %v", w)
	}
	k.want(k.call(staff, "PUT", "/api/documents/"+id+"/draft", draft), http.StatusOK)
	k.want(k.call(staff, "PUT", "/api/documents/"+id+"/working", changed), http.StatusOK)
	if r := k.call(staff, "PUT", "/api/documents/"+id+"/working", []byte("plain text")); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("a working copy that isn't a PDF: %d %s", r.Code, r.Body)
	}

	// Another user can't read, write or clear it.
	other := k.ctx(coretest.Attorney, "")
	for _, c := range []struct{ method, path string }{{"GET", "/draft"}, {"PUT", "/draft"}, {"DELETE", "/draft"}, {"PUT", "/working"}} {
		var body any = draft
		if c.path == "/working" {
			body = changed
		}
		if c.method != "PUT" {
			body = nil
		}
		if r := k.call(other, c.method, "/api/documents/"+id+c.path, body); r.Code != http.StatusNotFound {
			t.Errorf("another user %s %s: %d", c.method, c.path, r.Code)
		}
	}

	// Opening the same version again answers the document with the unsaved work.
	again := k.want(k.call(staff, "POST", "/api/documents", map[string]any{"file_id": file}), http.StatusOK).obj(t)
	if again["id"] != id || again["dirty"] != true || again["has_draft"] != true {
		t.Fatalf("reopen: %v", again)
	}

	// Save writes the working copy as a version and clears the draft.
	k.want(k.call(staff, "POST", "/api/documents/"+id+"/save", nil), http.StatusOK)
	d := k.want(k.call(staff, "GET", "/api/documents/"+id, nil), http.StatusOK).obj(t)
	if d["dirty"] != false || d["has_draft"] != false {
		t.Fatalf("after save: %v", d)
	}
	vs := k.versionsOf(file)
	if len(vs) != 2 || !bytes.Equal(k.download(file, vs[len(vs)-1]["id"].(string)), changed) {
		t.Fatalf("save after autosave: %d versions", len(vs))
	}
	// With nothing unsaved, opening the file makes a new working copy.
	fresh := k.open(staff, file)
	if fresh["id"] == id {
		t.Fatal("a clean document was reused")
	}

	// Save As clears the draft too; DELETE clears it on request.
	k.want(k.call(staff, "PUT", "/api/documents/"+id+"/draft", draft), http.StatusOK)
	k.want(k.call(staff, "POST", "/api/documents/"+id+"/save-as?matter_id="+k.Open+"&name=motion-copy.pdf", nil), http.StatusCreated)
	if d := k.want(k.call(staff, "GET", "/api/documents/"+id, nil), http.StatusOK).obj(t); d["has_draft"] != false {
		t.Fatalf("after save as: %v", d)
	}
	k.want(k.call(staff, "PUT", "/api/documents/"+id+"/draft", draft), http.StatusOK)
	k.want(k.call(staff, "DELETE", "/api/documents/"+id+"/draft", nil), http.StatusOK)
	if got := k.want(k.call(staff, "GET", "/api/documents/"+id+"/draft", nil), http.StatusOK).obj(t); got["draft"] != nil {
		t.Fatalf("after delete: %v", got)
	}
}

// A document made in the app (a merge, extracted pages) has no matter file: the app stages
// it as an upload, marks it unsaved with an empty PUT /working, and finds it again in
// GET /documents at startup. Save As publishes that same document and clears it.
func TestAutosaveKeepsDocumentsMadeInTheApp(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	data := synthPDF(2, "Extracted pages for Avery Sample")
	up := k.want(k.call(staff, "POST", "/api/uploads", map[string]any{"name": "Extracted Pages.pdf", "size": len(data)}), http.StatusCreated).obj(t)
	uid := up["upload_id"].(string)
	k.want(k.call(staff, "PUT", "/api/uploads/"+uid+"?offset=0", data), http.StatusOK)
	doc := k.want(k.call(staff, "POST", "/api/uploads/"+uid+"/finish", nil), http.StatusCreated).obj(t)
	id := doc["id"].(string)
	if doc["file_id"] != nil || doc["dirty"] != false {
		t.Fatalf("a staged copy: %v", doc)
	}

	// An empty body marks the working copy as unsaved work and keeps its bytes.
	marked := k.want(k.call(staff, "PUT", "/api/documents/"+id+"/working", nil), http.StatusOK).obj(t)
	if marked["dirty"] != true || int(marked["size"].(float64)) != len(data) {
		t.Fatalf("marked unsaved: %v", marked)
	}
	if r := k.want(k.call(staff, "GET", "/api/documents/"+id+"/content", nil), http.StatusOK); !bytes.Equal(r.Body, data) {
		t.Fatal("marking it unsaved changed the bytes")
	}
	// Another user can't mark it.
	if r := k.call(k.ctx(coretest.Attorney, ""), "PUT", "/api/documents/"+id+"/working", nil); r.Code != http.StatusNotFound {
		t.Errorf("another user marking it: %d", r.Code)
	}

	// Startup finds it in the viewer's documents: no file, unsaved.
	var listed []map[string]any
	k.want(k.call(staff, "GET", "/api/documents", nil), http.StatusOK).json(t, &listed)
	found := false
	for _, d := range listed {
		if d["id"] == id {
			found = d["file_id"] == nil && d["dirty"] == true
		}
	}
	if !found {
		t.Fatalf("the unsaved copy isn't listed as unsaved: %v", listed)
	}
	// The PDF home page says so.
	if r := k.page(coretest.Staff, staff, "/home"); !strings.Contains(r.Body, "Extracted Pages.pdf</a> (unsaved changes)") {
		t.Errorf("home page doesn't mark the unsaved copy:\n%s", r.Body)
	}

	// Edits autosaved on it, then Save As of that same document: published, clean, no draft.
	k.want(k.call(staff, "PUT", "/api/documents/"+id+"/draft", map[string]any{"version": 1, "value": map[string]any{"n": 1}}), http.StatusOK)
	final := synthPDF(3, "Extracted pages for Avery Sample, stamped")
	saved := k.want(k.call(staff, "POST", "/api/documents/"+id+"/save-as?matter_id="+k.Open+"&name=Exhibits.pdf", final), http.StatusCreated).obj(t)
	if saved["id"] != id {
		t.Fatalf("save as answered another document: %v", saved)
	}
	d := k.want(k.call(staff, "GET", "/api/documents/"+id, nil), http.StatusOK).obj(t)
	if d["dirty"] != false || d["has_draft"] != false || d["file_id"] == nil {
		t.Fatalf("after save as: %v", d)
	}
	vs := k.versionsOf(d["file_id"].(string))
	if len(vs) != 1 || !bytes.Equal(k.download(d["file_id"].(string), vs[0]["id"].(string)), final) {
		t.Fatalf("published file: %d versions", len(vs))
	}
}

// Print links: a one-time URL a new tab opens without the context header.
func TestPrintLinksServeOnce(t *testing.T) {
	k := installed(t)
	data := synthPDF(1, "Riley Placeholder exhibit")
	file := k.seedPDF(coretest.Staff, k.Open, "exhibit.pdf", data, false)
	staff := k.ctx(coretest.Staff, "")
	id := k.open(staff, file)["id"].(string)

	path := func(url string) string {
		t.Helper()
		if !strings.HasPrefix(url, "/m/pdf/api/print/") {
			t.Fatalf("print url %q", url)
		}
		return strings.TrimPrefix(url, "/m/pdf")
	}
	u := path(k.want(k.call(staff, "POST", "/api/documents/"+id+"/print", nil), http.StatusCreated).obj(t)["url"].(string))
	r := k.want(k.call("", "GET", u, nil), http.StatusOK)
	if !bytes.Equal(r.Body, data) || r.Header.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(r.Header.Get("Content-Disposition"), "inline") {
		t.Fatalf("print: %v", r.Header)
	}
	if r := k.call("", "GET", u, nil); r.Code != http.StatusNotFound {
		t.Errorf("a print link used twice: %d", r.Code)
	}
	if r := k.call("", "GET", "/api/print/not-a-token", nil); r.Code != http.StatusNotFound {
		t.Errorf("an unknown print link: %d", r.Code)
	}

	// Bytes the app holds in memory, named in the query.
	mem := synthPDF(2, "unsaved")
	u = path(k.want(k.call(staff, "POST", "/api/print?name=unsaved.pdf", mem), http.StatusCreated).obj(t)["url"].(string))
	r = k.want(k.call("", "GET", u, nil), http.StatusOK)
	if !bytes.Equal(r.Body, mem) || !strings.Contains(r.Header.Get("Content-Disposition"), "unsaved.pdf") {
		t.Fatalf("print bytes: %v", r.Header)
	}
	if r := k.call(staff, "POST", "/api/print", []byte("plain text")); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("printing something that isn't a PDF: %d", r.Code)
	}
	if r := k.call("", "POST", "/api/print", mem); r.Code == http.StatusCreated {
		t.Error("a print link made with no context token")
	}

	// Each viewer keeps four links; a fifth drops the oldest.
	var urls []string
	for range 5 {
		urls = append(urls, path(k.want(k.call(staff, "POST", "/api/documents/"+id+"/print", nil), http.StatusCreated).obj(t)["url"].(string)))
	}
	if r := k.call("", "GET", urls[0], nil); r.Code != http.StatusNotFound {
		t.Errorf("the oldest of five links: %d", r.Code)
	}
	for _, u := range urls[1:] {
		k.want(k.call("", "GET", u, nil), http.StatusOK)
	}
}

// Matter file lists: type=pdf keeps the PDFs; no type lists every file.
func TestMatterFilesTypeFilter(t *testing.T) {
	k := installed(t)
	k.seedPDF(coretest.Staff, k.Open, "brief.pdf", synthPDF(1, "brief"), false)
	k.seedPDF(coretest.Staff, k.Open, "PROD001.zip", []byte("PK\x03\x04 synthetic"), false)
	staff := k.ctx(coretest.Staff, "")
	names := func(q string) string {
		var files []map[string]any
		k.want(k.call(staff, "GET", "/api/matters/"+k.Open+"/files"+q, nil), http.StatusOK).json(t, &files)
		var out []string
		for _, f := range files {
			out = append(out, f["name"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := names("?type=pdf"); got != "brief.pdf" {
		t.Errorf("type=pdf: %s", got)
	}
	for _, q := range []string{"", "?type=all"} {
		if got := names(q); !strings.Contains(got, "brief.pdf") || !strings.Contains(got, "PROD001.zip") {
			t.Errorf("%q: %s", q, got)
		}
	}
}
