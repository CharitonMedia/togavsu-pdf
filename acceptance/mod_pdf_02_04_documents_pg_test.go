package acceptance

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-PDF-02: opening a matter PDF makes a workspace document; another user's id is
// refused. Staff reach every matter and open attorney-only files the same as attorneys.
func TestMODPDF02OpenMakesAWorkspaceDocument(t *testing.T) {
	k := installed(t)
	data := synthPDF(3, "Sample v. Placeholder, Testcounty")
	file := k.seedPDF(coretest.Staff, k.Open, "petition.pdf", data, false)
	staff := k.ctx(coretest.Staff, "")
	doc := k.open(staff, file)
	id := doc["id"].(string)
	if doc["file_id"] != file || doc["matter_id"] != k.Open || doc["name"] != "petition.pdf" || int(doc["size"].(float64)) != len(data) || doc["attorney_only"] != false {
		t.Fatalf("document: %v", doc)
	}
	// The working copy is in docs/<id>/ and holds the version's bytes.
	b, err := os.ReadFile(filepath.Join(k.work, "docs", id, "document.pdf"))
	if err != nil || !bytes.Equal(b, data) {
		t.Fatalf("working copy: %v", err)
	}
	// The viewer's list and get.
	var list []map[string]any
	k.want(k.call(staff, "GET", "/api/documents", nil), http.StatusOK).json(t, &list)
	if len(list) != 1 || list[0]["id"] != id {
		t.Fatalf("list: %v", list)
	}
	got := k.want(k.call(staff, "GET", "/api/documents/"+id, nil), http.StatusOK).obj(t)
	if got["dirty"] != false || got["sha256"] == "" {
		t.Fatalf("get: %v", got)
	}
	// The pickers list the matter and its PDFs.
	var files []map[string]any
	k.want(k.call(staff, "GET", "/api/matters/"+k.Open+"/files", nil), http.StatusOK).json(t, &files)
	if len(files) != 1 || files[0]["file_id"] != file || int(files[0]["size"].(float64)) != len(data) {
		t.Fatalf("matter files: %v", files)
	}
	other, _ := k.Matter("Sample v. Placeholder", "", nil)
	var matters []map[string]any
	k.want(k.call(staff, "GET", "/api/matters", nil), http.StatusOK).json(t, &matters)
	sawOpen, sawOther := false, false
	for _, m := range matters {
		sawOpen = sawOpen || m["id"] == k.Open
		sawOther = sawOther || m["id"] == other
	}
	if !sawOpen || !sawOther {
		t.Fatalf("staff matters picker: open %v other %v", sawOpen, sawOther)
	}

	// Another user's document id is 404 on every document endpoint.
	attorney := k.ctx(coretest.Attorney, "")
	for _, c := range []struct{ method, path string }{{"GET", "/api/documents/" + id}, {"GET", "/api/documents/" + id + "/content"},
		{"POST", "/api/documents/" + id + "/save"}, {"POST", "/api/documents/" + id + "/save-as?matter_id=" + k.Open}, {"DELETE", "/api/documents/" + id}} {
		if r := k.call(attorney, c.method, c.path, nil); r.Code != http.StatusNotFound {
			t.Errorf("another user's %s %s: %d", c.method, c.path, r.Code)
		}
	}
	// And as a grant inside a host command.
	if r := k.call(attorney, "POST", "/api/host/path_op_page_count", map[string]any{"grant": id}); r.Code != http.StatusNotFound {
		t.Errorf("another user's id as a grant: %d %s", r.Code, r.Body)
	}

	// Another matter's file the attorney added: staff see it in the picker and open it.
	const otherName = "exhibit.pdf"
	otherFile := k.seedPDF(coretest.Attorney, other, otherName, synthPDF(1, "Sample v. Placeholder exhibit"), false)
	k.open(attorney, otherFile)
	var otherFiles []map[string]any
	k.want(k.call(staff, "GET", "/api/matters/"+other+"/files", nil), http.StatusOK).json(t, &otherFiles)
	if len(otherFiles) != 1 || otherFiles[0]["file_id"] != otherFile {
		t.Errorf("staff listing another matter's files: %v", otherFiles)
	}
	otherDoc := k.open(staff, otherFile)
	otherPath := "/api/documents/" + otherDoc["id"].(string)

	// Purging the source in core revokes access to the existing working copy.
	k.Admin.Must(http.StatusOK, "POST", "/api/v1/files/"+otherFile+"/trash", nil)
	k.Admin.Must(http.StatusNoContent, "POST", "/api/v1/files/"+otherFile+"/purge", map[string]any{"confirm_name": otherName})
	k.want(k.call(staff, "GET", otherPath, nil), http.StatusNotFound)
	k.want(k.call(staff, "GET", otherPath+"/content", nil), http.StatusNotFound)

	// An attorney-only file: attorney and staff both open and list it; clients and
	// accountants have no access.
	aoFile := k.seedPDF(coretest.Attorney, k.Open, "strategy.pdf", synthPDF(1, "attorney work product"), true)
	ao := k.open(attorney, aoFile)
	if ao["attorney_only"] != true {
		t.Fatalf("attorney-only flag lost: %v", ao)
	}
	staffAO := k.open(staff, aoFile)
	if staffAO["attorney_only"] != true || staffAO["file_id"] != aoFile {
		t.Fatalf("staff opening an attorney-only file: %v", staffAO)
	}
	k.want(k.call(staff, "GET", "/api/matters/"+k.Open+"/files", nil), http.StatusOK).json(t, &files)
	sawAO := false
	for _, f := range files {
		if f["file_id"] == aoFile && f["attorney_only"] == true {
			sawAO = true
		}
	}
	if !sawAO {
		t.Errorf("the staff picker omitted an attorney-only file: %v", files)
	}
	for _, who := range []string{coretest.Accountant, coretest.ClientRole} {
		if r := k.call(k.ctx(who, ""), "POST", "/api/documents", map[string]any{"file_id": aoFile}); r.Code != http.StatusNotFound {
			t.Errorf("%s opening an attorney-only file: %d %s", who, r.Code, r.Body)
		}
	}

	// Not a PDF, an unknown file, no file id.
	txt := k.seedPDF(coretest.Staff, k.Open, "notes.pdf", []byte("plain text pretending"), false)
	if r := k.call(staff, "POST", "/api/documents", map[string]any{"file_id": txt}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("a file that isn't a PDF: %d %s", r.Code, r.Body)
	}
	if r := k.call(staff, "POST", "/api/documents", map[string]any{"file_id": "00000000-0000-7000-8000-000000000000"}); r.Code != http.StatusNotFound {
		t.Errorf("an unknown file: %d", r.Code)
	}
	if r := k.call(staff, "POST", "/api/documents", map[string]any{}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("no file id: %d", r.Code)
	}
	// Over max_input_mb.
	k.setSetting(map[string]any{"max_input_mb": 1})
	big := k.seedPDF(coretest.Staff, k.Open, "big.pdf", synthPDF(1, strings.Repeat("x", 1<<20)), false)
	if r := k.call(staff, "POST", "/api/documents", map[string]any{"file_id": big}); r.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a file over max_input_mb: %d %s", r.Code, r.Body)
	}

	// Close removes the working copy.
	k.want(k.call(staff, "DELETE", "/api/documents/"+id, nil), http.StatusOK)
	if _, err := os.Stat(filepath.Join(k.work, "docs", id)); !os.IsNotExist(err) {
		t.Fatalf("the working copy outlived close: %v", err)
	}
	k.want(k.call(staff, "GET", "/api/documents/"+id, nil), http.StatusNotFound)
}

// The matter tab's Open form makes a document and sends the person into the app.
func TestOpenFromTheMatterPage(t *testing.T) {
	k := installed(t)
	file := k.seedPDF(coretest.Staff, k.Open, "exhibit-a.pdf", synthPDF(1, "Exhibit A"), false)
	tok := k.ctx(coretest.Staff, k.Open)
	page := k.page(coretest.Staff, tok, "/matter")
	if page.Code != http.StatusOK || !strings.Contains(page.Body, "exhibit-a.pdf") {
		t.Fatalf("matter page: %d %s", page.Code, page.Body)
	}
	r := k.form(coretest.Staff, tok, "/api/documents", url.Values{"file_id": {file}, "_return": {"/app/?doc={id}"}})
	if r.Code != http.StatusSeeOther || !strings.HasPrefix(r.Loc, "/m/pdf/app/?") || !strings.Contains(r.Loc, "doc=") {
		t.Fatalf("open from the page: %d %q %s", r.Code, r.Loc, r.Body)
	}
	app := k.page(coretest.Staff, tok, "/app/")
	if app.Code != http.StatusOK || !strings.Contains(app.Body, "RaioPDF") {
		t.Fatalf("app entry: %d %s", app.Code, app.Body)
	}
	if asset := k.call("", "GET", "/app/assets/app.js", nil); asset.Code != http.StatusOK || !strings.Contains(asset.Header.Get("Content-Type"), "javascript") {
		t.Fatalf("app asset without a token: %d %s", asset.Code, asset.Header.Get("Content-Type"))
	}
	if r := k.call("", "GET", "/app/", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("app entry with no token: %d", r.Code)
	}
	if r := k.call("", "GET", "/app/../../etc/passwd.js", nil); r.Code == http.StatusOK {
		t.Fatal("an asset path left the app folder")
	}
}

// MOD-PDF-03: range reads return the right bytes for the large-document lane.
func TestMODPDF03RangeReads(t *testing.T) {
	k := installed(t)
	data := synthPDF(40, "Range read page with synthetic text for Avery Sample")
	file := k.seedPDF(coretest.Staff, k.Open, "long.pdf", data, false)
	staff := k.ctx(coretest.Staff, "")
	id := k.open(staff, file)["id"].(string)
	path := "/api/documents/" + id + "/content"

	whole := k.want(k.call(staff, "GET", path, nil), http.StatusOK)
	if !bytes.Equal(whole.Body, data) || whole.Header.Get("Accept-Ranges") != "bytes" || whole.Header.Get("Content-Type") != "application/pdf" {
		t.Fatalf("whole read: %d bytes, %v", len(whole.Body), whole.Header)
	}
	cases := []struct {
		rng        string
		start, end int
	}{{"bytes=0-0", 0, 0}, {"bytes=10-99", 10, 99}, {fmt.Sprintf("bytes=%d-", len(data)-17), len(data) - 17, len(data) - 1},
		{"bytes=-25", len(data) - 25, len(data) - 1}, {fmt.Sprintf("bytes=100-%d", len(data)+500), 100, len(data) - 1}}
	for _, c := range cases {
		r := k.call(staff, "GET", path, nil, "Range", c.rng)
		if r.Code != http.StatusPartialContent {
			t.Fatalf("%s: %d", c.rng, r.Code)
		}
		if !bytes.Equal(r.Body, data[c.start:c.end+1]) {
			t.Errorf("%s: wrong bytes", c.rng)
		}
		if want := fmt.Sprintf("bytes %d-%d/%d", c.start, c.end, len(data)); r.Header.Get("Content-Range") != want {
			t.Errorf("%s: Content-Range %q, want %q", c.rng, r.Header.Get("Content-Range"), want)
		}
	}
	// The app's frame has an opaque origin: the module exposes Content-Range to it.
	r := k.call(staff, "GET", path, nil, "Range", "bytes=0-9", "Origin", "null")
	if r.Code != http.StatusPartialContent || !strings.Contains(strings.Join(r.Header.Values("Access-Control-Expose-Headers"), ","), "Content-Range") {
		t.Errorf("opaque-origin range read: %d %v", r.Code, r.Header)
	}
	// Failure paths: a range past the end, another user, no token.
	if r := k.call(staff, "GET", path, nil, "Range", fmt.Sprintf("bytes=%d-", len(data)+10)); r.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("a range past the end: %d", r.Code)
	}
	if r := k.call(k.ctx(coretest.Attorney, ""), "GET", path, nil, "Range", "bytes=0-9"); r.Code != http.StatusNotFound {
		t.Errorf("another user's range read: %d", r.Code)
	}
	if r := k.call("", "GET", path, nil, "Range", "bytes=0-9"); r.Code != http.StatusUnauthorized {
		t.Errorf("a range read with no token: %d", r.Code)
	}
}

// MOD-PDF-04: Save writes a new version; Save As publishes a new file on the chosen
// matter; the source version is unchanged.
func TestMODPDF04SaveAndSaveAs(t *testing.T) {
	k := installed(t)
	orig := synthPDF(2, "Original answer of Riley Placeholder")
	file := k.seedPDF(coretest.Staff, k.Open, "answer.pdf", orig, false)
	v1 := k.versionsOf(file)[0]["id"].(string)
	staff := k.ctx(coretest.Staff, "")
	id := k.open(staff, file)["id"].(string)

	edited := synthPDF(2, "Annotated answer of Riley Placeholder")
	saved := k.want(k.call(staff, "POST", "/api/documents/"+id+"/save", edited), http.StatusOK).obj(t)
	vs := k.versionsOf(file)
	if len(vs) != 2 || saved["file_id"] != file || saved["version_id"] == v1 {
		t.Fatalf("after save: %d versions, %v", len(vs), saved)
	}
	if !bytes.Equal(k.download(file, saved["version_id"].(string)), edited) {
		t.Fatal("the new version doesn't hold the saved bytes")
	}
	if !bytes.Equal(k.download(file, v1), orig) {
		t.Fatal("the source version changed")
	}
	doc := k.want(k.call(staff, "GET", "/api/documents/"+id, nil), http.StatusOK).obj(t)
	if doc["version_id"] != saved["version_id"] || doc["dirty"] != false {
		t.Fatalf("the document after save: %v", doc)
	}
	// An empty body saves the working copy as it is.
	k.want(k.call(staff, "POST", "/api/documents/"+id+"/save", nil), http.StatusOK)
	if n := len(k.versionsOf(file)); n != 3 {
		t.Fatalf("an empty-body save made %d versions", n)
	}

	// Save As onto another matter the viewer can see.
	other, _ := k.Matter("Sample v. Placeholder", "", nil)
	renamed := synthPDF(2, "Copy for the other matter")
	as := k.want(k.call(staff, "POST", "/api/documents/"+id+"/save-as?matter_id="+other+"&name=answer-copy", renamed), http.StatusCreated).obj(t)
	newFile := k.fileOf(as["file_id"].(string))
	if newFile["matter_id"] != other || newFile["name"] != "answer-copy.pdf" || newFile["id"] == file {
		t.Fatalf("save as: %v", newFile)
	}
	if !bytes.Equal(k.download(as["file_id"].(string), as["version_id"].(string)), renamed) {
		t.Fatal("save as published other bytes")
	}
	if n := len(k.versionsOf(file)); n != 3 {
		t.Fatalf("save as changed the source file: %d versions", n)
	}
	if !bytes.Equal(k.download(file, v1), orig) {
		t.Fatal("the source version changed after save as")
	}

	// Failure paths.
	if r := k.call(staff, "POST", "/api/documents/"+id+"/save-as?matter_id="+noSuchMatter, renamed); r.Code != http.StatusNotFound {
		t.Errorf("save as onto a matter that doesn't exist: %d %s", r.Code, r.Body)
	}
	if r := k.call(staff, "POST", "/api/documents/"+id+"/save-as", renamed); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("save as with no matter: %d", r.Code)
	}
	if r := k.call(staff, "POST", "/api/documents/"+id+"/save", []byte("not a pdf")); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("saving bytes that aren't a PDF: %d", r.Code)
	}
	// Save As of an attorney-only file stays attorney-only.
	attorney := k.ctx(coretest.Attorney, "")
	aoFile := k.seedPDF(coretest.Attorney, k.Open, "memo.pdf", synthPDF(1, "memo"), true)
	aoDoc := k.open(attorney, aoFile)["id"].(string)
	aoAs := k.want(k.call(attorney, "POST", "/api/documents/"+aoDoc+"/save-as?matter_id="+other, nil), http.StatusCreated).obj(t)
	if k.fileOf(aoAs["file_id"].(string))["attorney_only"] != true {
		t.Error("save as of an attorney-only file lost the attorney-only flag")
	}

	// A document with no source file (a local upload) must use Save As.
	up := k.want(k.call(staff, "POST", "/api/uploads", map[string]any{"name": "scan", "size": len(orig)}), http.StatusCreated).obj(t)
	uid := up["upload_id"].(string)
	k.want(k.call(staff, "PUT", "/api/uploads/"+uid+"?offset=0", orig), http.StatusOK)
	upDoc := k.want(k.call(staff, "POST", "/api/uploads/"+uid+"/finish", nil), http.StatusCreated).obj(t)
	r := k.call(staff, "POST", "/api/documents/"+upDoc["id"].(string)+"/save", nil)
	if r.Code != http.StatusConflict || !strings.Contains(string(r.Body), "SAVE_AS_REQUIRED") {
		t.Fatalf("save of an upload: %d %s", r.Code, r.Body)
	}
	k.want(k.call(staff, "POST", "/api/documents/"+upDoc["id"].(string)+"/save-as?matter_id="+k.Open, nil), http.StatusCreated)
	// Now it stands for its new file, so Save works.
	k.want(k.call(staff, "POST", "/api/documents/"+upDoc["id"].(string)+"/save", nil), http.StatusOK)
}

// Someone saved a newer version while the file was open here: Save says who and when,
// writes nothing, and saves on top only when that version is named.
func TestSaveAsksBeforeGoingOverACoworkersNewerVersion(t *testing.T) {
	k := installed(t)
	file := k.seedPDF(coretest.Staff, k.Open, "answer.pdf", synthPDF(2, "Original answer of Riley Placeholder"), false)
	staff, attorney := k.ctx(coretest.Staff, ""), k.ctx(coretest.Attorney, "")
	mine, theirs := k.open(staff, file)["id"].(string), k.open(attorney, file)["id"].(string)

	attorneys := synthPDF(2, "The attorney's edits")
	saved := k.want(k.call(attorney, "POST", "/api/documents/"+theirs+"/save", attorneys), http.StatusOK).obj(t)
	edited := synthPDF(2, "The staff member's edits")
	r := k.want(k.call(staff, "POST", "/api/documents/"+mine+"/save", edited), http.StatusConflict).obj(t)
	refusal := r["error"].(map[string]any)
	newer, _ := refusal["details"].(map[string]any)
	if refusal["code"] != "NEWER_VERSION" || newer["version_id"] != saved["version_id"] || newer["saved_by"] != k.Attorney.ID ||
		newer["saved_by_name"] == "" || newer["saved_at"] == "" {
		t.Fatalf("a save over a coworker's version: %v", r)
	}
	if n := len(k.versionsOf(file)); n != 2 {
		t.Fatalf("a refused save left %d versions", n)
	}
	on := k.want(k.call(staff, "POST", "/api/documents/"+mine+"/save?replace_version="+saved["version_id"].(string), edited), http.StatusOK).obj(t)
	if n := len(k.versionsOf(file)); n != 3 || !bytes.Equal(k.download(file, on["version_id"].(string)), edited) ||
		!bytes.Equal(k.download(file, saved["version_id"].(string)), attorneys) {
		t.Fatalf("saving on top: %d versions, or a version holds other bytes", n)
	}

	// Save As keeps both without asking: it never touches the file.
	k.want(k.call(attorney, "POST", "/api/documents/"+theirs+"/save", synthPDF(1, "Late")), http.StatusConflict)
	k.want(k.call(attorney, "POST", "/api/documents/"+theirs+"/save-as?matter_id="+k.Open+"&name=answer-copy.pdf", synthPDF(1, "Late")), http.StatusCreated)
	if n := len(k.versionsOf(file)); n != 3 {
		t.Fatalf("save as left %d versions on the first file", n)
	}
}

// Chunked uploads of a local PDF.
func TestChunkedUploads(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	data := synthPDF(5, "dropped from the desktop")
	up := k.want(k.call(staff, "POST", "/api/uploads", map[string]any{"name": "dropped.pdf", "size": len(data)}), http.StatusCreated).obj(t)
	uid := up["upload_id"].(string)
	half := len(data) / 2
	k.want(k.call(staff, "PUT", "/api/uploads/"+uid, data[:half], "X-Upload-Offset", "0"), http.StatusOK)
	// A wrong offset is refused and says where to resume.
	bad := k.call(staff, "PUT", "/api/uploads/"+uid+"?offset=0", data[half:])
	if bad.Code != http.StatusConflict || int(bad.obj(t)["received"].(float64)) != half {
		t.Fatalf("a wrong offset: %d %s", bad.Code, bad.Body)
	}
	if r := k.call(staff, "POST", "/api/uploads/"+uid+"/finish", nil); r.Code != http.StatusConflict {
		t.Fatalf("finish before the last chunk: %d", r.Code)
	}
	// Another user can't touch it.
	if r := k.call(k.ctx(coretest.Attorney, ""), "PUT", fmt.Sprintf("/api/uploads/%s?offset=%d", uid, half), data[half:]); r.Code != http.StatusNotFound {
		t.Fatalf("another user's upload: %d", r.Code)
	}
	k.want(k.call(staff, "PUT", fmt.Sprintf("/api/uploads/%s?offset=%d", uid, half), data[half:]), http.StatusOK)
	doc := k.want(k.call(staff, "POST", "/api/uploads/"+uid+"/finish", nil), http.StatusCreated).obj(t)
	if doc["origin"] != "upload" || doc["file_id"] != nil || int(doc["size"].(float64)) != len(data) {
		t.Fatalf("finished upload: %v", doc)
	}
	got := k.want(k.call(staff, "GET", "/api/documents/"+doc["id"].(string)+"/content", nil), http.StatusOK)
	if !bytes.Equal(got.Body, data) {
		t.Fatal("the upload's bytes changed")
	}
	// Too much, not a PDF, abort.
	up2 := k.want(k.call(staff, "POST", "/api/uploads", map[string]any{"name": "x.pdf", "size": 4}), http.StatusCreated).obj(t)
	if r := k.call(staff, "PUT", "/api/uploads/"+up2["upload_id"].(string)+"?offset=0", []byte("%PDF-1.7 too long")); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a chunk past the size: %d", r.Code)
	}
	k.want(k.call(staff, "PUT", "/api/uploads/"+up2["upload_id"].(string)+"?offset=0", []byte("abcd")), http.StatusOK)
	if r := k.call(staff, "POST", "/api/uploads/"+up2["upload_id"].(string)+"/finish", nil); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("an upload that isn't a PDF: %d", r.Code)
	}
	up3 := k.want(k.call(staff, "POST", "/api/uploads", map[string]any{"name": "y.pdf", "size": 10}), http.StatusCreated).obj(t)
	k.want(k.call(staff, "DELETE", "/api/uploads/"+up3["upload_id"].(string), nil), http.StatusOK)
	if _, err := os.Stat(filepath.Join(k.work, "tmp", up3["upload_id"].(string)+".part")); !os.IsNotExist(err) {
		t.Fatal("an aborted upload left its file")
	}
	if r := k.call(staff, "POST", "/api/uploads", map[string]any{"name": "z.pdf", "size": 0}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("an upload with no size: %d", r.Code)
	}
}
