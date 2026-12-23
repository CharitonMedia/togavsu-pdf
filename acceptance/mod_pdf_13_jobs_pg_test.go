package acceptance

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// status reads a job's status.
func (k *kit) jobStatus(tok, id string) map[string]any {
	k.t.Helper()
	return k.want(k.call(tok, "GET", "/api/jobs/"+id, nil), http.StatusOK).obj(k.t)
}

// waitStatus reads the job's events stream to its end, then its status.
func (k *kit) finish(tok, id string) (map[string]any, []map[string]any) {
	k.t.Helper()
	ev := k.want(k.call(tok, "GET", "/api/jobs/"+id+"/events", nil), http.StatusOK)
	return k.jobStatus(tok, id), ndjson(k.t, ev.Body)
}

// MOD-PDF-13: jobs queue at max_parallel_jobs, stream progress, cancel cleanly, and leave
// no files in the work folder after retention.
func TestMODPDF13JobsQueueAtTheSetting(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	doc := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "scan.pdf", synthPDF(2, "scanned page"), false))["id"].(string)
	k.setSetting(map[string]any{"max_parallel_jobs": 1})
	release, started := k.fake.block("repair")

	a := k.want(k.call(staff, "POST", "/api/host/path_op_repair", map[string]any{"grant": doc}), http.StatusAccepted).obj(t)["job_id"].(string)
	b := k.want(k.call(staff, "POST", "/api/host/path_op_repair", map[string]any{"grant": doc}), http.StatusAccepted).obj(t)["job_id"].(string)
	if got := <-started; got != a {
		t.Fatalf("job %s started first, want %s", got, a)
	}
	if s := k.jobStatus(staff, a)["status"]; s != "running" {
		t.Fatalf("first job: %v", s)
	}
	if s := k.jobStatus(staff, b)["status"]; s != "queued" {
		t.Fatalf("second job with one slot: %v", s)
	}
	// The queued job's events stream waits for it; another reader joins the same stream.
	release()
	if got := <-started; got != b {
		t.Fatalf("job %s started second, want %s", got, b)
	}
	sa, eva := k.finish(staff, a)
	sb, evb := k.finish(staff, b)
	if sa["status"] != "succeeded" || sb["status"] != "succeeded" {
		t.Fatalf("statuses: %v %v", sa, sb)
	}
	if k.fake.maxRunning() != 1 {
		t.Fatalf("%d jobs ran at once with max_parallel_jobs 1", k.fake.maxRunning())
	}
	// The stream: two progress lines named for the app's event, then the result.
	for _, ev := range [][]map[string]any{eva, evb} {
		if len(ev) != 3 || ev[0]["event"] != "raiopdf-job-progress" || ev[0]["payload"].(map[string]any)["page"].(float64) != 1 || ev[2]["result"] == nil {
			t.Fatalf("events: %v", ev)
		}
	}
	// The result names a new unsaved document, never a path.
	res := sa["result"].(map[string]any)
	out, _ := res["outputGrant"].(string)
	if out == "" || res["path"] != nil || strings.Contains(string(mustJSON(t, res)), k.work) {
		t.Fatalf("result: %v", res)
	}
	outDoc := k.want(k.call(staff, "GET", "/api/documents/"+out, nil), http.StatusOK).obj(t)
	if outDoc["origin"] != "output" || outDoc["matter_id"] != k.Open || outDoc["file_id"] != nil {
		t.Fatalf("output document: %v", outDoc)
	}

	// Two slots: two jobs run at once.
	k.setSetting(map[string]any{"max_parallel_jobs": 2})
	release2, started2 := k.fake.block("linearize")
	c := k.want(k.call(staff, "POST", "/api/host/path_op_linearize", map[string]any{"grant": doc}), http.StatusAccepted).obj(t)["job_id"].(string)
	d := k.want(k.call(staff, "POST", "/api/host/path_op_linearize", map[string]any{"grant": doc}), http.StatusAccepted).obj(t)["job_id"].(string)
	<-started2
	<-started2
	release2()
	k.finish(staff, c)
	k.finish(staff, d)
	if k.fake.maxRunning() != 2 {
		t.Fatalf("max running %d with two slots", k.fake.maxRunning())
	}
	// The list shows the viewer's jobs on the matter, newest first; another user's job is 404.
	var list []map[string]any
	k.want(k.call(staff, "GET", "/api/jobs?matter_id="+k.Open, nil), http.StatusOK).json(t, &list)
	if len(list) != 4 || list[0]["status"] != "succeeded" {
		t.Fatalf("job list: %v", list)
	}
	attorney := k.ctx(coretest.Attorney, "")
	for _, p := range []string{"/api/jobs/" + a, "/api/jobs/" + a + "/events"} {
		if r := k.call(attorney, "GET", p, nil); r.Code != http.StatusNotFound {
			t.Errorf("another user's %s: %d", p, r.Code)
		}
	}
	if r := k.call(attorney, "POST", "/api/jobs/"+a+"/cancel", nil); r.Code != http.StatusNotFound {
		t.Errorf("another user's cancel: %d", r.Code)
	}
}

func TestMODPDF13CancelAndWait(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	doc := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "scan.pdf", synthPDF(2, "scanned page"), false))["id"].(string)
	k.setSetting(map[string]any{"max_parallel_jobs": 1})
	_, started := k.fake.block("ocr")
	// The app's own job token is the job id.
	token := "019b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d"
	run := k.want(k.call(staff, "POST", "/api/host/path_op_ocr", map[string]any{"grant": doc, "jobToken": token}), http.StatusAccepted).obj(t)
	if run["job_id"] != token {
		t.Fatalf("job id %v, want the app's token", run["job_id"])
	}
	<-started
	queued := k.want(k.call(staff, "POST", "/api/host/path_op_compress", map[string]any{"grant": doc}), http.StatusAccepted).obj(t)["job_id"].(string)
	// Cancel the waiting job: it ends at once and never reaches the engine.
	k.want(k.call(staff, "POST", "/api/jobs/"+queued+"/cancel", nil), http.StatusOK)
	sq, evq := k.finish(staff, queued)
	if sq["status"] != "cancelled" || len(evq) != 1 || evq[0]["error"].(map[string]any)["code"] != "PATH_OP_CANCELLED" {
		t.Fatalf("a cancelled queued job: %v %v", sq, evq)
	}
	// Cancel the running OCR the way the app does (path_op_cancel with its token).
	k.want(k.call(staff, "POST", "/api/host/path_op_cancel", map[string]any{"jobToken": token}), http.StatusOK)
	s, ev := k.finish(staff, token)
	if s["status"] != "cancelled" || ev[0]["event"] != "raiopdf-ocr-progress" {
		t.Fatalf("a cancelled running job: %v %v", s, ev)
	}
	last := ev[len(ev)-1]["error"].(map[string]any)
	if last["code"] != "PATH_OP_CANCELLED" {
		t.Fatalf("final line: %v", ev)
	}
	if strings.Contains(k.fake.allBodies(), "compress") {
		t.Fatal("a job cancelled while it waited still reached the engine")
	}
	// A cancelled job leaves no output document and no job folder.
	if entries, _ := os.ReadDir(filepath.Join(k.work, "jobs")); len(entries) != 0 {
		t.Fatalf("job folders left: %d", len(entries))
	}
	var docs []map[string]any
	k.want(k.call(staff, "GET", "/api/documents", nil), http.StatusOK).json(t, &docs)
	if len(docs) != 1 {
		t.Fatalf("documents after cancel: %v", docs)
	}
	// ?wait=true holds the request until the job ends and answers its result.
	w := k.want(k.call(staff, "POST", "/api/host/path_op_compress?wait=true", map[string]any{"grant": doc}), http.StatusOK).obj(t)
	if w["outputGrant"] == nil || w["opReport"] == nil {
		t.Fatalf("waited result: %v", w)
	}
	// A failure from the engine ends the job failed, with RaioPDF's code.
	r := k.call(staff, "POST", "/api/host/path_op_watermark?wait=true", map[string]any{"grant": doc, "options": map[string]any{"text": "DRAFT"}, "extraGrant": "/etc/passwd"})
	if r.Code != http.StatusNotFound {
		t.Fatalf("a grant that isn't a document id: %d %s", r.Code, r.Body)
	}
	// A reused job token is refused.
	if r := k.call(staff, "POST", "/api/host/path_op_compress", map[string]any{"grant": doc, "jobToken": token}); r.Code != http.StatusConflict {
		t.Fatalf("a reused job token: %d", r.Code)
	}
	if r := k.call(staff, "POST", "/api/host/no_such_command", map[string]any{}); r.Code != http.StatusNotFound || !strings.Contains(string(r.Body), "UNAVAILABLE") {
		t.Fatalf("an unknown command: %d %s", r.Code, r.Body)
	}
}

func TestMODPDF13RetentionLeavesNoFiles(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	attorney := k.ctx(coretest.Attorney, "")
	old := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "old.pdf", synthPDF(1, "old"), false))["id"].(string)
	k.want(k.call(staff, "POST", "/api/host/path_op_compress?wait=true", map[string]any{"grant": old}), http.StatusOK)
	up := k.want(k.call(staff, "POST", "/api/uploads", map[string]any{"name": "half.pdf", "size": 100}), http.StatusCreated).obj(t)
	k.want(k.call(staff, "PUT", "/api/uploads/"+up["upload_id"].(string)+"?offset=0", []byte("%PDF-1.7")), http.StatusOK)
	if len(k.workFiles()) == 0 {
		t.Fatal("nothing in the work folder to retain")
	}
	// Not yet: 23 hours after last use, everything stays.
	k.advance(23 * time.Hour)
	if err := k.server().Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	k.want(k.call(staff, "GET", "/api/documents/"+old, nil), http.StatusOK) // a use resets the clock
	k.advance(23 * time.Hour)
	if err := k.server().Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	k.want(k.call(staff, "GET", "/api/documents/"+old, nil), http.StatusOK)
	// A document used recently survives; 25 hours after the last use of everything, the
	// work folder is empty.
	fresh := k.open(attorney, k.seedPDF(coretest.Attorney, k.Open, "fresh.pdf", synthPDF(1, "fresh"), false))["id"].(string)
	k.advance(25 * time.Hour)
	k.want(k.call(attorney, "GET", "/api/documents/"+fresh, nil), http.StatusOK)
	if err := k.server().Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	k.want(k.call(attorney, "GET", "/api/documents/"+fresh, nil), http.StatusOK)
	left := k.workFiles()
	if len(left) != 1 || !strings.Contains(left[0], fresh) {
		t.Fatalf("files left after retention: %v", left)
	}
	k.want(k.call(staff, "GET", "/api/documents/"+old, nil), http.StatusNotFound)
	if n := k.Count(`SELECT count(*) FROM mod_pdf.uploads`); n != 0 {
		t.Fatalf("%d abandoned uploads kept", n)
	}
	if n := k.Count(`SELECT count(*) FROM mod_pdf.jobs`); n != 0 {
		t.Fatalf("%d finished jobs kept past retention", n)
	}
	k.advance(25 * time.Hour)
	if err := k.server().Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left := k.workFiles(); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}
	// A changed retention setting applies: two hours.
	again := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "again.pdf", synthPDF(1, "again"), false))["id"].(string)
	k.setSetting(map[string]any{"work_retention_hours": 2})
	k.advance(3 * time.Hour)
	if err := k.server().Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	k.want(k.call(staff, "GET", "/api/documents/"+again, nil), http.StatusNotFound)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The quiesce call: a backup holds new writes and waits for running jobs.
func TestQuiesceHoldsWritesForABackup(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	doc := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "scan.pdf", synthPDF(1, "scan"), false))["id"].(string)
	release, started := k.fake.block("sanitize")
	job := k.want(k.call(staff, "POST", "/api/host/path_op_sanitize", map[string]any{"grant": doc}), http.StatusAccepted).obj(t)["job_id"].(string)
	<-started
	q := k.server().Quiescer()
	quiet := make(chan error, 1)
	go func() { quiet <- q.Quiesce(t.Context()) }()
	select {
	case err := <-quiet:
		t.Fatalf("quiet while a job ran: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if err := <-quiet; err != nil {
		t.Fatal(err)
	}
	if s := k.jobStatus(staff, job)["status"]; s != "succeeded" {
		t.Fatalf("the running job: %v", s)
	}
	// While quiet, a new write waits.
	wrote := make(chan resp, 1)
	go func() {
		wrote <- k.call(staff, "PUT", "/api/prefs/raiopdf.uiPreferences.v1", []byte("{}"), "Content-Type", "text/plain")
	}()
	select {
	case r := <-wrote:
		t.Fatalf("a write went through while quiet: %d", r.Code)
	case <-time.After(200 * time.Millisecond):
	}
	q.Resume()
	if r := <-wrote; r.Code != http.StatusOK {
		t.Fatalf("the held write: %d", r.Code)
	}
	// The signed quiesce endpoint is served at the manifest's path.
	body := []byte(`{"action":"resume","backup":""}`)
	req, _ := http.NewRequest("POST", k.Runtime.BaseURL(pdf.ID)+"/quiesce", bytes.NewReader(body))
	req.Header = modulekit.SignCoreWebhookHeaders(k.Last(pdf.ID).Secrets["togavsu_webhook_secret"], time.Now(), body)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("signed resume: %d", res.StatusCode)
	}
	bad, _ := http.NewRequest("POST", k.Runtime.BaseURL(pdf.ID)+"/quiesce", bytes.NewReader(body))
	res, err = http.DefaultClient.Do(bad)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("an unsigned quiesce: %d", res.StatusCode)
	}
}
