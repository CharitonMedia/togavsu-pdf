//go:build containersmoke

// Package containersmoke is the module's container smoke test (docs/PRD.md section 12):
// the real module image, started the way the supervisor starts a module (user 65532,
// every capability dropped, no-new-privileges, the module's secrets as files and a data
// volume at /var/lib/togavsu-pdf), wired to the core from the kit's coretest. Through the
// core's /m/pdf/ route it opens a fixture PDF, runs OCR, Bates numbering and verified
// redaction on it, and checks the outputs that come back as core files.
//
// Run it with scripts/ci/container-smoke.sh <image>, which builds nothing and sets
// PDF_SMOKE_IMAGE. It needs Docker and TOGAVSU_TEST_DATABASE_URL (Postgres reachable on
// the host network), like the acceptance suite.
//
// testdata/scan.pdf is synthetic (the core's fixture names): a one-page caption set in
// Typst with formbook's Liberation Serif and rasterized by Ghostscript's pdfimage8 device
// at 150 dpi, so it has no text layer until OCR runs.
package containersmoke

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

const moduleID = "pdf"

// Poll interval while waiting for the container to answer /healthz. There is no
// deadline: the wait ends when the module answers or its container stops.
const healthPoll = 500 * time.Millisecond

type container struct {
	name   string
	volume string
	base   *url.URL
	err    error
}

func TestContainerSmoke(t *testing.T) {
	image := os.Getenv("PDF_SMOKE_IMAGE")
	if image == "" {
		t.Fatal("PDF_SMOKE_IMAGE is not set; run scripts/ci/container-smoke.sh <image>")
	}
	name := os.Getenv("PDF_SMOKE_NAME")
	if name == "" {
		name = "claude-pdf-smoke"
	}

	c := coretest.New(t)
	dbHost, dbName := database(t, c.DatabaseURL)

	var (
		mu  sync.Mutex
		run *container
	)
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		if run != nil {
			stop(t, run)
		}
	})
	c.Serve(moduleID, func(m coretest.Module) http.Handler {
		mu.Lock()
		defer mu.Unlock()
		if run != nil {
			stop(t, run)
		}
		run = start(t, image, name, m, dbHost, dbName)
		if run.err != nil {
			err := run.err
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "module container did not start: "+err.Error(), http.StatusBadGateway)
			})
		}
		return httputil.NewSingleHostReverseProxy(run.base)
	})

	files, err := modulekit.ReadDir(filepath.Join("..", "..", "package"))
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signed, _, err := modulekit.BuildInstallable(priv, files)
	if err != nil {
		t.Fatal(err)
	}
	c.TrustKey("PDF smoke test key", pub)
	c.Install(signed)
	c.ApproveAll(moduleID)
	mu.Lock()
	started := run
	mu.Unlock()
	if started == nil {
		t.Fatal("the core never deployed the module")
	}
	if started.err != nil {
		t.Fatalf("module container: %v", started.err)
	}

	s := &smoke{t: t, c: c, matter: c.Open}
	s.ctx = s.contextToken(coretest.Attorney)
	adminCtx := s.contextToken(coretest.Admin)

	// Capture diagnostics right after container startup, before any engine call,
	// so MOD-PDF-18 can verify the engine starts on demand.
	diagBefore := s.callAs(adminCtx, "GET", "/api/diagnostics", nil, http.StatusOK)

	brief := s.publish(coretest.Attorney, "smoke-brief.pdf", textPDF(
		"Sample v. Placeholder, Case No. 2026-0001",
		"See Marbury v. Madison, 5 U.S. 137 (1803) and 28 U.S.C. s. 1331.",
	))

	t.Run("smoke_open_range_bates", func(t *testing.T) {
		s := s.sub(t)
		scan, err := os.ReadFile(filepath.Join("testdata", "scan.pdf"))
		if err != nil {
			t.Fatal(err)
		}
		source := s.publish(coretest.Attorney, "smoke-scan.pdf", scan)

		// Open the file as a workspace document and read a byte range of it.
		doc := s.call("POST", "/api/documents", map[string]any{"file_id": source}, http.StatusOK, http.StatusCreated)
		docID, _ := doc["id"].(string)
		if docID == "" {
			t.Fatalf("open document: no id in %v", doc)
		}
		head := s.raw("GET", "/api/documents/"+docID+"/content", nil, "Range", "bytes=0-4")
		if head.Code != http.StatusPartialContent || head.Body != "%PDF-" {
			t.Fatalf("range read: %d %q", head.Code, head.Body)
		}

		// The fixture is a scan: no text layer yet.
		if n := s.locate(source, "Placeholder"); n != 0 {
			t.Fatalf("the scanned fixture already has %d text matches", n)
		}

		// OCR makes it searchable.
		ocr := s.tool("ocr_pdf", map[string]any{"input": source, "output_name": "smoke-ocr.pdf", "languages": []string{"eng"}})
		ocrFile := s.output(ocr)
		if v, _ := ocr["verifiedPages"].(float64); v < 1 {
			t.Fatalf("OCR verified no pages: %v", ocr)
		}
		if n := s.locate(ocrFile, "Placeholder"); n < 1 {
			t.Fatal("OCR output has no searchable text")
		}

		// Bates numbering.
		bates := s.output(s.tool("bates_stamp", map[string]any{"input": ocrFile, "output_name": "smoke-bates.pdf", "prefix": "SMOKE"}))
		if n := s.locate(bates, "SMOKE000001"); n < 1 {
			t.Fatal("Bates output has no SMOKE000001 stamp")
		}
		if !strings.HasPrefix(s.download(coretest.Attorney, bates), "%PDF-") {
			t.Fatal("the Bates output core file is not a PDF")
		}

		// The source file is unchanged: still one version.
		var versions struct {
			Data []any `json:"data"`
		}
		s.coreJSON(coretest.Attorney, "/api/v1/files/"+source+"/versions", &versions)
		if len(versions.Data) != 1 {
			t.Fatalf("source file has %d versions, want 1", len(versions.Data))
		}
	})

	// MOD-PDF-06: agent ops for PDF/A conversion, literal text replacement, and
	// Table of Authorities against the real engine.
	t.Run("MOD-PDF-06_AgentOpsRealEngine", func(t *testing.T) {
		s := s.sub(t)

		// pdfa_convert: produces a PDF/A-2b document detected by document_facts and XMP.
		pdfa := s.op("pdfa_convert", map[string]any{"grant": brief, "flavor": "pdfa-2b", "matter_id": s.matter})
		pdfaFile := s.opOutputFile(pdfa)
		facts := s.op("document_facts", map[string]any{"grant": pdfaFile})
		if claimed, _ := facts["pdfaClaimed"].(bool); !claimed {
			t.Fatalf("pdfa_convert output did not claim PDF/A in document_facts: %v", facts)
		}
		pdfaBytes := s.download(coretest.Attorney, pdfaFile)
		if !strings.Contains(pdfaBytes, "pdfaid:part") || !strings.Contains(pdfaBytes, "pdfaid:conformance") || !strings.Contains(pdfaBytes, "/OutputIntents") {
			t.Fatal("pdfa_convert output is missing PDF/A XMP identification or output intent")
		}
		if badFlavor := s.raw("POST", "/api/ops/pdfa_convert?wait=true", mustJSONBytes(t, map[string]any{
			"grant": brief, "flavor": "pdfa-9", "matter_id": s.matter,
		})); badFlavor.Code != http.StatusUnprocessableEntity {
			t.Fatalf("pdfa_convert with invalid flavor: %d %s", badFlavor.Code, badFlavor.Body)
		}

		// replace_text: replaced text re-extracts and original text is gone.
		replaced := s.op("replace_text", map[string]any{
			"grant":      brief,
			"operations": []map[string]string{{"find": "Placeholder", "replace": "Respondent"}},
			"matter_id":  s.matter,
		})
		replacedFile := s.opOutputFile(replaced)
		if n := s.locate(replacedFile, "Respondent"); n < 1 {
			t.Fatalf("replace_text output does not contain replaced text: %v", replaced)
		}
		if n := s.locate(replacedFile, "Placeholder"); n != 0 {
			t.Fatalf("replace_text output still contains original text (%d matches)", n)
		}
		if emptyOps := s.raw("POST", "/api/ops/replace_text?wait=true", mustJSONBytes(t, map[string]any{
			"grant": brief, "operations": []any{}, "matter_id": s.matter,
		})); emptyOps.Code != http.StatusUnprocessableEntity {
			t.Fatalf("replace_text with empty operations: %d %s", emptyOps.Code, emptyOps.Body)
		}

		// table_of_authorities: detects authorities from the fixture brief and renders the TOA page.
		toa := s.op("table_of_authorities", map[string]any{"grant": brief, "matter_id": s.matter})
		if count, _ := toa["authorityCount"].(float64); count < 1 {
			t.Fatalf("table_of_authorities detected no authorities: %v", toa)
		}
		toaFile := s.opOutputFile(toa)
		if n := s.locate(toaFile, "5 U.S. 137"); n < 1 {
			t.Fatalf("table_of_authorities output does not list detected authority: %v", toa)
		}
		toaPrepended := s.op("table_of_authorities", map[string]any{"grant": brief, "prepend": true, "matter_id": s.matter})
		if pc, _ := toaPrepended["pageCount"].(float64); pc != 2 {
			t.Fatalf("prepended table_of_authorities pageCount = %v, want 2", toaPrepended["pageCount"])
		}
		plain := s.publish(coretest.Attorney, "smoke-plain.pdf", textPDF("No citations on this page."))
		if noAuth := s.raw("POST", "/api/ops/table_of_authorities?wait=true", mustJSONBytes(t, map[string]any{
			"grant": plain, "matter_id": s.matter,
		})); noAuth.Code != http.StatusUnprocessableEntity || !strings.Contains(noAuth.Body, "NO_AUTHORITIES") {
			t.Fatalf("table_of_authorities on plain PDF: %d %s", noAuth.Code, noAuth.Body)
		}
	})

	t.Run("MOD-PDF-07_OCRSearchableAndCoverage", func(t *testing.T) {
		runMODPDF07(s.sub(t), started.name)
	})

	t.Run("MOD-PDF-08_VerifiedRedaction", func(t *testing.T) {
		runMODPDF08(s.sub(t))
	})

	t.Run("MOD-PDF-09_ProductionSet", func(t *testing.T) {
		runMODPDF09(s.sub(t))
	})

	t.Run("MOD-PDF-10_PrepareForFilingMissouriAndSplit", func(t *testing.T) {
		runMODPDF10(s.sub(t))
	})

	// MOD-PDF-11 (real Node lane): firm court pack values apply in prepare_for_filing
	// and cite the firm setting, and resetting restores the bundled rule.
	t.Run("MOD-PDF-11_FirmPackValuesRealLane", func(t *testing.T) {
		s := s.sub(t)
		s.callAs(adminCtx, "PUT", "/api/packs/missouri-efiling/values", []map[string]any{
			{"pointer": "/recommendedMaxFileBytes", "value": 100},
			{"pointer": "/maxFileBytes", "value": 100},
		}, http.StatusOK)
		preflightWarn := s.tool("prepare_for_filing", map[string]any{"input": brief, "pack": "missouri-efiling"})
		sizeWarn := findCheck(t, preflightWarn, "file-size")
		if sizeWarn["status"] != "warn" || !strings.Contains(fmt.Sprint(sizeWarn["authority"]), "Firm setting (changed by ") {
			t.Fatalf("prepare_for_filing with firm value: %v", sizeWarn)
		}
		s.callAs(adminCtx, "DELETE", "/api/packs/missouri-efiling/values?pointer="+url.QueryEscape("/maxFileBytes"), nil, http.StatusOK)
		s.callAs(adminCtx, "DELETE", "/api/packs/missouri-efiling/values?pointer="+url.QueryEscape("/recommendedMaxFileBytes"), nil, http.StatusOK)
		preflightPass := s.tool("prepare_for_filing", map[string]any{"input": brief, "pack": "missouri-efiling"})
		sizePass := findCheck(t, preflightPass, "file-size")
		if sizePass["status"] != "pass" || strings.Contains(fmt.Sprint(sizePass["authority"]), "Firm setting (") {
			t.Fatalf("prepare_for_filing after reset: %v", sizePass)
		}
		// Firm pack copied from missouri-efiling works in the real Node lane too.
		s.callAs(adminCtx, "POST", "/api/packs", map[string]any{
			"from": "missouri-efiling", "id": "testcounty-local", "name": "Testcounty Local",
		}, http.StatusCreated)
		s.callAs(adminCtx, "PUT", "/api/packs/testcounty-local/values", []map[string]any{
			{"pointer": "/recommendedMaxFileBytes", "value": 100},
			{"pointer": "/maxFileBytes", "value": 100},
		}, http.StatusOK)
		firmRes := s.tool("prepare_for_filing", map[string]any{"input": brief, "pack": "testcounty-local"})
		firmSize := findCheck(t, firmRes, "file-size")
		if firmSize["status"] != "warn" || !strings.Contains(fmt.Sprint(firmSize["authority"]), "Firm setting (changed by ") {
			t.Fatalf("prepare_for_filing on firm pack: %v", firmSize)
		}
		s.callAs(adminCtx, "DELETE", "/api/packs/testcounty-local", nil, http.StatusOK)
	})

	t.Run("MOD-PDF-12_FormbookMissouriCaptionTemplate", func(t *testing.T) {
		runMODPDF12(s.sub(t))
	})

	// Run MOD-PDF-18 last: it sets engine_idle_minutes=1 and waits for the
	// running Stirling engine to stop on idle.
	t.Run("MOD-PDF-18_ContainerSecurityIdleStopAndTrivy", func(t *testing.T) {
		runMODPDF18(s.sub(t), adminCtx, image, started.name, files, diagBefore)
	})
}

// --- the container ---

func start(t *testing.T, image, name string, m coretest.Module, dbHost, dbName string) *container {
	run := &container{name: name, volume: name + "-data"}
	secrets := t.TempDir()
	if err := os.Chmod(secrets, 0o755); err != nil {
		run.err = err
		return run
	}
	for k, v := range m.Deployment.Secrets {
		// World-readable: the module runs as 65532, the test as the CI user. Test secrets only.
		if err := os.WriteFile(filepath.Join(secrets, k), []byte(v), 0o644); err != nil {
			run.err = err
			return run
		}
	}
	port, err := freePort()
	if err != nil {
		run.err = err
		return run
	}
	_ = docker("rm", "-f", name)
	if out, err := dockerOut("volume", "create", run.volume); err != nil {
		run.err = fmt.Errorf("volume create: %v: %s", err, out)
		return run
	}
	args := []string{"run", "-d", "--name", name, "--network", "host",
		"--user", "65532:65532", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true",
		"-v", secrets + ":/run/secrets:ro", "-v", run.volume + ":/var/lib/togavsu-pdf",
		image,
		"-listen", "127.0.0.1:" + strconv.Itoa(port), "-core", m.CoreURL, "-secrets", "/run/secrets",
		"-db-host", dbHost, "-db-name", dbName}
	if out, err := dockerOut(args...); err != nil {
		run.err = fmt.Errorf("docker run: %v: %s", err, out)
		return run
	}
	run.base = &url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(port)}
	for {
		resp, err := http.Get(run.base.String() + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return run
			}
		}
		state, _ := dockerOut("inspect", "-f", "{{.State.Running}}", name)
		if strings.TrimSpace(state) != "true" {
			logs, _ := dockerOut("logs", name)
			run.err = fmt.Errorf("the module container stopped before /healthz answered 200:\n%s", logs)
			return run
		}
		time.Sleep(healthPoll)
	}
}

func stop(t *testing.T, run *container) {
	if t.Failed() {
		if logs, err := dockerOut("logs", run.name); err == nil {
			t.Logf("module container log:\n%s", logs)
		}
	}
	_ = docker("rm", "-f", run.name)
	_ = docker("volume", "rm", "-f", run.volume)
}

func docker(args ...string) error {
	_, err := dockerOut(args...)
	return err
}

func dockerOut(args ...string) (string, error) {
	out, err := exec.Command("docker", args...).CombinedOutput()
	return string(out), err
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// database is the Postgres host:port and database name the module connects to.
func database(t *testing.T, dsn string) (host, name string) {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host, strings.TrimPrefix(u.Path, "/")
}

// --- calls ---

type smoke struct {
	t      *testing.T
	c      *coretest.Core
	matter string
	ctx    string
}

func (s *smoke) sub(t *testing.T) *smoke {
	cp := *s
	cp.t = t
	return &cp
}

func (s *smoke) matterFileCount() int {
	s.t.Helper()
	r := s.raw("GET", "/api/matters/"+s.matter+"/files", nil)
	if r.Code != http.StatusOK {
		s.t.Fatalf("list matter files: %d %s", r.Code, r.Body)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(r.Body), &items); err != nil {
		s.t.Fatalf("list matter files: not JSON array: %s", r.Body)
	}
	return len(items)
}

type coreFileInfo struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	AttorneyOnly bool   `json:"attorney_only"`
}

func (s *smoke) coreFile(who, fileID string) coreFileInfo {
	s.t.Helper()
	var f coreFileInfo
	s.coreJSON(who, "/api/v1/files/"+fileID, &f)
	return f
}

func (s *smoke) contextToken(who string) string {
	s.t.Helper()
	r := s.c.As(who).Do("POST", "/api/v1/modules/"+moduleID+"/context-tokens", map[string]any{"matter_id": s.matter})
	if r.Code != http.StatusCreated {
		s.t.Fatalf("context token: %d %s", r.Code, r.Body)
	}
	tok, _ := r.JSON["token"].(string)
	return tok
}

// resp is a module answer.
type resp struct {
	Code int
	Body string
}

// raw calls the module through the core's /m/pdf/ route the way an agent (or the app in
// its opaque-origin frame) does: the attorney's context token in X-Togavsu-Context-Token
// and no session cookie, so the core asks for no CSRF token.
func (s *smoke) raw(method, path string, body []byte, headers ...string) resp {
	s.t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, s.c.URL+"/m/"+moduleID+path, rd)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set(coretest.ContextHeader, s.ctx)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return resp{Code: res.StatusCode, Body: string(b)}
}

func (s *smoke) call(method, path string, body any, codes ...int) map[string]any {
	s.t.Helper()
	return s.callAs(s.ctx, method, path, body, codes...)
}

func (s *smoke) callAs(ctxTok, method, path string, body any, codes ...int) map[string]any {
	s.t.Helper()
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			s.t.Fatal(err)
		}
	}
	prev := s.ctx
	s.ctx = ctxTok
	r := s.raw(method, path, b)
	s.ctx = prev
	ok := false
	for _, code := range codes {
		ok = ok || r.Code == code
	}
	if !ok {
		s.t.Fatalf("%s %s: %d %s", method, path, r.Code, r.Body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(r.Body), &out); err != nil {
		s.t.Fatalf("%s %s: not JSON: %s", method, path, r.Body)
	}
	return out
}

func findCheck(t *testing.T, report map[string]any, checkID string) map[string]any {
	t.Helper()
	checks, _ := report["checks"].([]any)
	for _, item := range checks {
		m, _ := item.(map[string]any)
		if m["checkId"] == checkID {
			return m
		}
	}
	t.Fatalf("check %q not found in %v", checkID, report)
	return nil
}

// tool runs an MCP tool through the agent API and waits for it. Inputs name core file
// ids; a tool that writes names its output with output_name (the agent API takes no
// paths), and its output goes on the smoke matter.
func (s *smoke) tool(name string, args map[string]any) map[string]any {
	s.t.Helper()
	if _, ok := args["output_name"]; ok {
		args["matter_id"] = s.matter
	}
	out := s.call("POST", "/api/tools/"+name+"?wait=true", args, http.StatusOK)
	if res, ok := out["result"].(map[string]any); ok {
		out = res
	}
	if okv, present := out["ok"]; present && okv != true {
		s.t.Fatalf("tool %s failed: %v", name, out)
	}
	return out
}

// output is the core file id of a tool's output.
func (s *smoke) output(result map[string]any) string {
	s.t.Helper()
	id, _ := result["output"].(string)
	if id == "" {
		s.t.Fatalf("no output file id in %v", result)
	}
	return id
}

// op runs an op through the agent API and waits for it.
func (s *smoke) op(name string, args map[string]any) map[string]any {
	s.t.Helper()
	out := s.call("POST", "/api/ops/"+name+"?wait=true", args, http.StatusOK)
	if res, ok := out["result"].(map[string]any); ok {
		return res
	}
	return out
}

// opOutputFile returns the published core file id from an op result.
func (s *smoke) opOutputFile(result map[string]any) string {
	s.t.Helper()
	out, _ := result["output"].(map[string]any)
	id, _ := out["file_id"].(string)
	if id == "" {
		s.t.Fatalf("no published output file_id in %v", result)
	}
	return id
}

func mustJSONBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// textPDF builds a minimal valid one-page PDF with Helvetica text lines.
func textPDF(lines ...string) []byte {
	return pagesTextPDF(12, lines)
}

// pagesTextPDF builds a minimal valid multi-page PDF with Helvetica text lines per page.
// An empty slice produces a valid blank page.
func pagesTextPDF(fontSize int, pages ...[]string) []byte {
	var kids strings.Builder
	for i := range pages {
		if i > 0 {
			kids.WriteByte(' ')
		}
		fmt.Fprintf(&kids, "%d 0 R", 4+2*i)
	}

	objs := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		fmt.Sprintf("2 0 obj\n<< /Type /Pages /Kids [%s] /Count %d >>\nendobj\n", kids.String(), len(pages)),
		"3 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n",
	}
	for i, lines := range pages {
		pageObj := 4 + 2*i
		contentObj := 5 + 2*i
		var stream strings.Builder
		if len(lines) > 0 {
			fmt.Fprintf(&stream, "BT\n/F1 %d Tf\n72 700 Td\n%d TL\n", fontSize, fontSize+6)
			for j, line := range lines {
				if j > 0 {
					stream.WriteString("T*\n")
				}
				esc := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(line)
				fmt.Fprintf(&stream, "(%s) Tj\n", esc)
			}
			stream.WriteString("ET\n")
		}
		content := stream.String()
		objs = append(objs,
			fmt.Sprintf("%d 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>\nendobj\n", pageObj, contentObj),
			fmt.Sprintf("%d 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", contentObj, len(content), content),
		)
	}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, obj := range objs {
		offsets[i] = buf.Len()
		buf.WriteString(obj)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return buf.Bytes()
}

func (s *smoke) locate(fileID, query string) int {
	s.t.Helper()
	res := s.tool("locate_text", map[string]any{"input": fileID, "query": query})
	n, _ := res["matchCount"].(float64)
	return int(n)
}

// publish uploads data as a new core file on the smoke matter, as a person would.
func (s *smoke) publish(who, name string, data []byte) string {
	s.t.Helper()
	sum := sha256.Sum256(data)
	u := s.c.As(who)
	up := u.Must(http.StatusCreated, "POST", "/api/v1/file-uploads", map[string]any{
		"file_name": name, "size_bytes": len(data), "sha256": hex.EncodeToString(sum[:]),
		"media_type": "application/pdf", "matter_id": s.matter})
	id, _ := up.JSON["id"].(string)
	// The core takes the bytes in chunks of the size it answers, then a complete.
	chunk, _ := up.JSON["chunk_size_bytes"].(float64)
	if chunk < 1 {
		s.t.Fatalf("upload: no chunk size in %v", up.JSON)
	}
	for off := 0; off < len(data); off += int(chunk) {
		end := min(off+int(chunk), len(data))
		r := u.Raw("PUT", "/api/v1/file-uploads/"+id, data[off:end], "Content-Type", "application/octet-stream",
			"Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, end-1, len(data)))
		if r.Code/100 != 2 {
			s.t.Fatalf("upload: %d %s", r.Code, r.Body)
		}
	}
	u.Must(http.StatusOK, "POST", "/api/v1/file-uploads/"+id+"/complete", map[string]any{})
	f := u.Must(http.StatusCreated, "POST", "/api/v1/files", map[string]any{"upload_id": id, "matter_id": s.matter, "name": name})
	fid, _ := f.JSON["id"].(string)
	return fid
}

func (s *smoke) coreJSON(who, path string, v any) {
	s.t.Helper()
	r := s.c.As(who).Do("GET", path, nil)
	if r.Code != http.StatusOK {
		s.t.Fatalf("GET %s: %d %s", path, r.Code, r.Body)
	}
	if err := json.NewDecoder(bytes.NewReader([]byte(r.Body))).Decode(v); err != nil && err != io.EOF {
		s.t.Fatal(err)
	}
}

func (s *smoke) download(who, fileID string) string {
	s.t.Helper()
	var vs struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	s.coreJSON(who, "/api/v1/files/"+fileID+"/versions", &vs)
	if len(vs.Data) == 0 {
		s.t.Fatalf("file %s has no versions", fileID)
	}
	r := s.c.As(who).Do("GET", "/api/v1/files/"+fileID+"/versions/"+vs.Data[0].ID+"/download", nil)
	if r.Code != http.StatusOK {
		s.t.Fatalf("download %s: %d", fileID, r.Code)
	}
	return r.Body
}
