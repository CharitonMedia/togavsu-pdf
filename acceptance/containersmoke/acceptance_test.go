//go:build containersmoke

package containersmoke

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// Poll interval while waiting for the Stirling engine to stop on idle in MOD-PDF-18.
// There is no deadline: the wait ends when diagnostics report engine.running == false
// or the container stops.
const idlePoll = 5 * time.Second

// MOD-PDF-07: OCR makes a scanned fixture searchable and reports verified, missing and
// garbled pages honestly. All scanned fixtures are built in the test (no external binary
// fixtures).
func TestMODPDF07_OCRSearchableAndCoverage(t *testing.T) {
	s := newSmoke(t)
	t.Run("MOD-PDF-07", func(t *testing.T) {
		s := s.sub(t)

		// Positive path: build a 1-page scanned fixture in-test by rasterizing a synthetic PDF
		// with Ghostscript inside the running module container, confirm no text layer before OCR,
		// then run ocr_pdf and verify searchable text and verifiedPages.
		scanned := rasterizePDF(t, s.container, pagesTextPDF(18, []string{
			"Sample v. Placeholder",
			"Case No. 2026-0001",
			"Example Law LLC",
		}))
		scanFile := s.publish(coretest.Attorney, "mod07-scan.pdf", scanned)
		if n := s.locate(scanFile, "Placeholder"); n != 0 {
			t.Fatalf("in-test scanned fixture already has %d text matches before OCR", n)
		}

		ocr := s.tool("ocr_pdf", map[string]any{
			"input":       scanFile,
			"output_name": "mod07-ocr.pdf",
			"languages":   []string{"eng"},
		})
		if v, _ := ocr["verifiedPages"].(float64); v != 1 {
			t.Fatalf("OCR verifiedPages = %v, want 1 (%v)", ocr["verifiedPages"], ocr)
		}
		if g, _ := ocr["garbledPages"].(float64); g != 0 {
			t.Fatalf("OCR garbledPages = %v, want 0 (%v)", ocr["garbledPages"], ocr)
		}
		ocrFile := s.output(ocr)
		if n := s.locate(ocrFile, "Placeholder"); n < 1 {
			t.Fatalf("OCR output missing searchable text for Placeholder: %v", ocr)
		}
		if n := s.locate(ocrFile, "2026-0001"); n < 1 {
			t.Fatalf("OCR output missing searchable text for 2026-0001: %v", ocr)
		}

		// Failure path 1 (missing text page): a 2-page scanned PDF whose second page is blank.
		// OCR must fail verification, report the missing text on page 2, and publish no file.
		partialScan := rasterizePDF(t, s.container, pagesTextPDF(18,
			[]string{"Sample v. Placeholder", "Case No. 2026-0001"},
			[]string{},
		))
		missingSrc := s.publish(coretest.Attorney, "mod07-missing.pdf", partialScan)
		beforeMissing := s.matterFileCount()
		missingResp := s.raw("POST", "/api/tools/ocr_pdf?wait=true", mustJSONBytes(t, map[string]any{
			"input":       missingSrc,
			"output_name": "mod07-missing-out.pdf",
			"languages":   []string{"eng"},
			"matter_id":   s.matter,
		}))
		if missingResp.Code != http.StatusUnprocessableEntity {
			t.Fatalf("OCR on missing-text scan: status %d, want 422 (%s)", missingResp.Code, missingResp.Body)
		}
		missingCode, missingMsg := parseAPIError(t, missingResp.Body)
		if missingCode != "OCR_UNVERIFIED" || !strings.Contains(missingMsg, "page(s) 2 have no extractable text") {
			t.Fatalf("OCR missing-text error = (%q, %q), want OCR_UNVERIFIED mentioning page(s) 2", missingCode, missingMsg)
		}
		if after := s.matterFileCount(); after != beforeMissing {
			t.Fatalf("OCR missing-text failure published files: count %d -> %d", beforeMissing, after)
		}

		// Failure path 2 (garbled text layer): a 1-page PDF whose existing text layer fails
		// scoreGarbledPage (>= 40 non-whitespace chars, alphaRatio < 0.60, punctRatio > 0.25).
		// With force=false (skip-text), OCR keeps that layer, verification fails honestly with
		// garbled page reporting, and no output file is published.
		garbledSrc := s.publish(coretest.Attorney, "mod07-garbled.pdf", pagesTextPDF(12, []string{
			"!@#$%^&*+=[]{}|;:',.<>?/~!@#$%^&*+=[]{}|;:',.<>?/~abc123",
		}))
		beforeGarbled := s.matterFileCount()
		garbledResp := s.raw("POST", "/api/tools/ocr_pdf?wait=true", mustJSONBytes(t, map[string]any{
			"input":       garbledSrc,
			"output_name": "mod07-garbled-out.pdf",
			"languages":   []string{"eng"},
			"force":       false,
			"matter_id":   s.matter,
		}))
		if garbledResp.Code != http.StatusUnprocessableEntity {
			t.Fatalf("OCR on garbled-text PDF: status %d, want 422 (%s)", garbledResp.Code, garbledResp.Body)
		}
		garbledCode, garbledMsg := parseAPIError(t, garbledResp.Body)
		if garbledCode != "OCR_UNVERIFIED" || !strings.Contains(strings.ToLower(garbledMsg), "garbled") {
			t.Fatalf("OCR garbled-text error = (%q, %q), want OCR_UNVERIFIED mentioning garbled", garbledCode, garbledMsg)
		}
		if after := s.matterFileCount(); after != beforeGarbled {
			t.Fatalf("OCR garbled-text failure published files: count %d -> %d", beforeGarbled, after)
		}
	})
}

// MOD-PDF-08: verified redaction removes the text (re-extraction finds none) and writes
// no output when verification fails.
func TestMODPDF08_VerifiedRedaction(t *testing.T) {
	s := newSmoke(t)
	t.Run("MOD-PDF-08", func(t *testing.T) {
		s := s.sub(t)

		src := s.publish(coretest.Attorney, "mod08-source.pdf", textPDF(
			"Sample v. Placeholder, Case No. 2026-0001",
			"Client Avery Sample in Testcounty.",
		))
		if n := s.locate(src, "Placeholder"); n < 1 {
			t.Fatalf("source PDF has no Placeholder text before redaction")
		}

		// Positive path: verified redaction removes the term and re-extraction finds none.
		red := s.tool("redact_terms", map[string]any{
			"input":       src,
			"output_name": "mod08-redacted.pdf",
			"terms":       []string{"Placeholder"},
		})
		if surviving, _ := red["survivingTerms"].([]any); len(surviving) != 0 {
			t.Fatalf("redaction reported surviving terms: %v", surviving)
		}
		redFile := s.output(red)
		if !strings.HasPrefix(s.download(coretest.Attorney, redFile), "%PDF-") {
			t.Fatal("redacted output is not a PDF")
		}
		if n := s.locate(redFile, "Placeholder"); n != 0 {
			t.Fatalf("re-extraction after redaction still found %d matches for Placeholder", n)
		}

		// Failure path: an all-punctuation term cannot be verified removed after Stirling runs
		// (verifyTermsRemoved flags it as surviving), so redact_terms must return 422
		// REDACTION_UNVERIFIED and publish no file on the matter.
		beforeFail := s.matterFileCount()
		failResp := s.raw("POST", "/api/tools/redact_terms?wait=true", mustJSONBytes(t, map[string]any{
			"input":       src,
			"output_name": "mod08-unverified.pdf",
			"terms":       []string{"Placeholder", "---"},
			"matter_id":   s.matter,
		}))
		if failResp.Code != http.StatusUnprocessableEntity {
			t.Fatalf("unverified redaction: status %d, want 422 (%s)", failResp.Code, failResp.Body)
		}
		failCode, failMsg := parseAPIError(t, failResp.Body)
		if failCode != "REDACTION_UNVERIFIED" || !strings.Contains(failMsg, "NOT written") {
			t.Fatalf("unverified redaction error = (%q, %q), want REDACTION_UNVERIFIED mentioning NOT written", failCode, failMsg)
		}
		if after := s.matterFileCount(); after != beforeFail {
			t.Fatalf("unverified redaction published files: count %d -> %d", beforeFail, after)
		}
	})
}

// MOD-PDF-09: a production set publishes Bates-numbered PDFs, index, DAT, draft
// privilege log and the package ZIP; production outputs are attorney-only by default.
func TestMODPDF09_ProductionSet(t *testing.T) {
	s := newSmoke(t)
	t.Run("MOD-PDF-09", func(t *testing.T) {
		s := s.sub(t)

		prodDoc := s.publish(coretest.Attorney, "mod09-contract.pdf", textPDF(
			"Sample v. Placeholder, Case No. 2026-0001",
			"Agreement between Avery Sample and Riley Placeholder.",
		))
		privDoc := s.publish(coretest.Attorney, "mod09-advice.pdf", textPDF(
			"Confidential attorney-client advice from Jordan Testwell to Avery Sample.",
		))
		if s.coreFile(coretest.Attorney, prodDoc).AttorneyOnly {
			t.Fatal("source fixture should not start attorney-only")
		}

		// Positive path: one produced document with CONFIDENTIAL designation and one withheld
		// document with privilege asserted; include index and Concordance DAT load file.
		res := s.tool("build_production_set", map[string]any{
			"sources": []map[string]any{
				{
					"path":        prodDoc,
					"designation": "CONFIDENTIAL",
					"custodian":   "Avery Sample",
					"status":      "produce",
				},
				{
					"path":              privDoc,
					"custodian":         "Jordan Testwell",
					"status":            "withhold",
					"privilegeAsserted": "Attorney-client privilege",
					"basis":             "Confidential legal advice on Case No. 2026-0001",
				},
			},
			"prefix":           "MOD09",
			"includeIndex":     true,
			"includeLoadFiles": true,
			"output_name":      "mod09-production",
		})

		if wc, _ := res["withheldCount"].(float64); wc != 1 {
			t.Fatalf("withheldCount = %v, want 1 (%v)", res["withheldCount"], res)
		}
		if nn, _ := res["nextNumber"].(float64); nn != 3 {
			t.Fatalf("nextNumber = %v, want 3 (%v)", res["nextNumber"], res)
		}

		outputs, _ := res["outputs"].([]any)
		if len(outputs) < 2 {
			t.Fatalf("production outputs = %v, want produced PDF and slip sheet", outputs)
		}
		firstBates, _ := outputs[0].(string)
		if firstBates == "" {
			t.Fatalf("first production output file id missing: %v", outputs)
		}
		if n := s.locate(firstBates, "MOD09000001"); n < 1 {
			t.Fatalf("first Bates output missing MOD09000001 stamp")
		}
		if n := s.locate(firstBates, "CONFIDENTIAL"); n < 1 {
			t.Fatalf("first Bates output missing CONFIDENTIAL designation")
		}

		indexPDF, _ := res["indexPdf"].(string)
		indexCSV, _ := res["indexCsv"].(string)
		loadFileDAT, _ := res["loadFileDat"].(string)
		privLog, _ := res["privilegeLogLocation"].(string)
		for label, id := range map[string]string{
			"indexPdf":             indexPDF,
			"indexCsv":             indexCSV,
			"loadFileDat":          loadFileDAT,
			"privilegeLogLocation": privLog,
		} {
			if id == "" {
				t.Fatalf("production result missing %s: %v", label, res)
			}
		}
		if !strings.HasPrefix(s.download(coretest.Attorney, indexPDF), "%PDF-") {
			t.Fatal("production-index.pdf is not a PDF")
		}
		if n := s.locate(indexPDF, "MOD09000001"); n < 1 {
			t.Fatal("production-index.pdf does not list MOD09000001")
		}
		if csvBody := s.download(coretest.Attorney, indexCSV); !strings.Contains(csvBody, "MOD09000001") {
			t.Fatalf("production-index.csv missing MOD09000001: %q", csvBody)
		}
		datBody := s.download(coretest.Attorney, loadFileDAT)
		if !strings.Contains(datBody, "MOD09000001") || !strings.Contains(datBody, "CONFIDENTIAL") || !strings.Contains(datBody, "\u00fe") {
			t.Fatalf("production.dat missing expected Concordance content: %q", datBody)
		}
		privBody := s.download(coretest.Attorney, privLog)
		if !strings.Contains(privBody, "Attorney-client privilege") || !strings.Contains(privBody, "Withheld") {
			t.Fatalf("draft-privilege-log.csv missing expected privilege row: %q", privBody)
		}

		// Verify package_zip is a valid ZIP containing the production artifacts.
		pkgZip, _ := res["package_zip"].(map[string]any)
		zipFileID, _ := pkgZip["file_id"].(string)
		if zipFileID == "" {
			t.Fatalf("production result missing package_zip: %v", res)
		}
		zipRaw := []byte(s.download(coretest.Attorney, zipFileID))
		zr, err := zip.NewReader(bytes.NewReader(zipRaw), int64(len(zipRaw)))
		if err != nil {
			t.Fatalf("package_zip is not a valid ZIP: %v", err)
		}
		var hasBatesPDF, hasIndexPDF, hasIndexCSV, hasDAT, hasPrivLog bool
		for _, zf := range zr.File {
			base := filepath.Base(zf.Name)
			switch {
			case strings.Contains(base, "MOD09000001") && strings.HasSuffix(base, ".pdf"):
				hasBatesPDF = true
			case base == "production-index.pdf":
				hasIndexPDF = true
			case base == "production-index.csv":
				hasIndexCSV = true
			case base == "production.dat":
				hasDAT = true
			case base == "draft-privilege-log.csv":
				hasPrivLog = true
			}
		}
		if !hasBatesPDF || !hasIndexPDF || !hasIndexCSV || !hasDAT || !hasPrivLog {
			t.Fatalf("package_zip missing expected entries (bates=%v indexPDF=%v indexCSV=%v dat=%v privLog=%v)",
				hasBatesPDF, hasIndexPDF, hasIndexCSV, hasDAT, hasPrivLog)
		}

		// Every published production file and the package ZIP must be attorney-only by default.
		published, _ := res["published"].([]any)
		if len(published) == 0 {
			t.Fatalf("production result has empty published list: %v", res)
		}
		for _, entry := range published {
			item, _ := entry.(map[string]any)
			fid, _ := item["file_id"].(string)
			if fid == "" {
				t.Fatalf("published entry missing file_id: %v", item)
			}
			if cf := s.coreFile(coretest.Attorney, fid); !cf.AttorneyOnly {
				t.Fatalf("production output %s (%s) is not attorney-only by default", cf.Name, fid)
			}
		}
		if cf := s.coreFile(coretest.Attorney, zipFileID); !cf.AttorneyOnly {
			t.Fatalf("production package ZIP %s (%s) is not attorney-only by default", cf.Name, zipFileID)
		}

		// Failure path: withholding without privilegeAsserted is rejected and publishes nothing.
		beforeFail := s.matterFileCount()
		failResp := s.raw("POST", "/api/tools/build_production_set?wait=true", mustJSONBytes(t, map[string]any{
			"sources":   []map[string]any{{"path": privDoc, "status": "withhold"}},
			"prefix":    "MOD09FAIL",
			"matter_id": s.matter,
		}))
		if failResp.Code < 400 || failResp.Code >= 500 {
			t.Fatalf("withhold without privilegeAsserted: status %d, want 4xx (%s)", failResp.Code, failResp.Body)
		}
		if after := s.matterFileCount(); after != beforeFail {
			t.Fatalf("failed production published files: count %d -> %d", beforeFail, after)
		}
	})
}

// MOD-PDF-10: Prepare for Filing with missouri-efiling runs preflight with citations
// and splits an oversized file under the pack's limit.
func TestMODPDF10_PrepareForFilingMissouriAndSplit(t *testing.T) {
	s := newSmoke(t)
	t.Run("MOD-PDF-10", func(t *testing.T) {
		s := s.sub(t)

		// Missouri eFiling sets maxFileBytes = 7,000,000 and recommendedMaxFileBytes = 5,000,000.
		// Build a 4-page synthetic PDF (~7.6 MB total, ~1.9 MB per page) in-test.
		const missouriMaxBytes = 7_000_000
		oversizedBytes := oversizedPDF(t, 4, 900, 700)
		if len(oversizedBytes) <= missouriMaxBytes {
			t.Fatalf("oversized fixture is only %d bytes, want > %d", len(oversizedBytes), missouriMaxBytes)
		}
		oversizedFile := s.publish(coretest.Attorney, "mod10-oversized.pdf", oversizedBytes)

		// Preflight with missouri-efiling reports citations on every check and warns on file-size.
		preflight := s.tool("prepare_for_filing", map[string]any{
			"input": oversizedFile,
			"pack":  "missouri-efiling",
		})
		checks, _ := preflight["checks"].([]any)
		if len(checks) == 0 {
			t.Fatalf("prepare_for_filing returned no checks: %v", preflight)
		}
		for _, item := range checks {
			chk, _ := item.(map[string]any)
			if strings.TrimSpace(fmt.Sprint(chk["authority"])) == "" {
				t.Fatalf("preflight check %v is missing an authority citation", chk["checkId"])
			}
		}
		sizeCheck := findCheck(t, preflight, "file-size")
		if sizeCheck["status"] != "warn" {
			t.Fatalf("file-size check status = %v, want warn (%v)", sizeCheck["status"], sizeCheck)
		}
		if !strings.Contains(fmt.Sprint(sizeCheck["authority"]), "Missouri eFiling") {
			t.Fatalf("file-size check missing Missouri eFiling citation: %v", sizeCheck)
		}

		// Build a filing packet with split-by-size: splits into >= 2 parts under the pack limit.
		packet := s.tool("build_filing_packet", map[string]any{
			"sources": []map[string]any{
				{"path": oversizedFile, "displayName": "mod10-oversized.pdf"},
			},
			"pack":            "missouri-efiling",
			"selectedStepIds": []string{"split-by-size"},
			"output_name":     "mod10-filing-packet",
		})
		parts, _ := packet["outputs"].([]any)
		if len(parts) < 2 {
			t.Fatalf("build_filing_packet produced %d part(s), want >= 2 (%v)", len(parts), packet)
		}
		totalPages := 0
		for i, p := range parts {
			partID, _ := p.(string)
			if partID == "" {
				t.Fatalf("filing packet part %d missing file id: %v", i, parts)
			}
			raw := s.download(coretest.Attorney, partID)
			if !strings.HasPrefix(raw, "%PDF-") {
				t.Fatalf("filing packet part %d (%s) is not a PDF", i, partID)
			}
			if len(raw) > missouriMaxBytes {
				t.Fatalf("filing packet part %d (%s) is %d bytes, exceeds Missouri limit %d", i, partID, len(raw), missouriMaxBytes)
			}
			pc := s.op("page_count", map[string]any{"grant": partID})
			n, _ := pc["pageCount"].(float64)
			if n < 1 {
				t.Fatalf("filing packet part %d has invalid pageCount: %v", i, pc)
			}
			totalPages += int(n)
		}
		if totalPages != 4 {
			t.Fatalf("split parts total %d pages, want 4", totalPages)
		}

		// Failure path: an unknown court pack is rejected.
		badPack := s.raw("POST", "/api/tools/prepare_for_filing?wait=true", mustJSONBytes(t, map[string]any{
			"input": oversizedFile,
			"pack":  "no-such-pack",
		}))
		if badPack.Code != http.StatusUnprocessableEntity {
			t.Fatalf("prepare_for_filing with unknown pack: status %d, want 422 (%s)", badPack.Code, badPack.Body)
		}
	})
}

// MOD-PDF-12: a formbook template for a Missouri court renders a caption page from
// caption fields.
func TestMODPDF12_FormbookMissouriCaptionTemplate(t *testing.T) {
	s := newSmoke(t)
	t.Run("MOD-PDF-12", func(t *testing.T) {
		s := s.sub(t)

		const court = "eighth-circuit/missouri/federal/eastern-district"

		listResp := s.raw("GET", "/api/templates", nil)
		if listResp.Code != http.StatusOK {
			t.Fatalf("GET /api/templates: %d %s", listResp.Code, listResp.Body)
		}
		var templates []struct {
			Court    string   `json:"court"`
			Doctypes []string `json:"doctypes"`
		}
		if err := json.Unmarshal([]byte(listResp.Body), &templates); err != nil {
			t.Fatalf("GET /api/templates: invalid JSON: %v (%s)", err, listResp.Body)
		}
		foundCourt := false
		for _, tmpl := range templates {
			if tmpl.Court == court {
				for _, dt := range tmpl.Doctypes {
					if dt == "complaint" {
						foundCourt = true
					}
				}
			}
		}
		if !foundCourt {
			t.Fatalf("GET /api/templates did not list %s complaint: %v", court, templates)
		}

		// Positive path: render a Missouri federal court caption page with synthetic fields.
		rendered := s.call("POST", "/api/templates/render", map[string]any{
			"court":     court,
			"doctype":   "complaint",
			"part":      "caption",
			"matter_id": s.matter,
			"fields": map[string]any{
				"case_number": "4:26-cv-00001",
				"division":    "EASTERN DIVISION",
				"caption": map[string]any{
					"parties": []map[string]any{
						{"names": "AVERY SAMPLE,", "designation": "Plaintiff,"},
						{"names": "RILEY PLACEHOLDER,", "designation": "Defendant."},
					},
				},
				"title": "COMPLAINT",
				"date":  "December 18, 2026",
				"signature": []map[string]any{
					{
						"firm":   "EXAMPLE LAW LLC",
						"signer": "/s/ Jordan Testwell",
						"lines":  []string{"Jordan Testwell"},
					},
				},
				"attorneys_for": "Attorney for Plaintiff",
			},
		}, http.StatusCreated)
		docID, _ := rendered["id"].(string)
		if docID == "" {
			t.Fatalf("render template returned no document id: %v", rendered)
		}
		content := s.raw("GET", "/api/documents/"+docID+"/content", nil)
		if content.Code != http.StatusOK || !strings.HasPrefix(content.Body, "%PDF-") {
			t.Fatalf("rendered caption content: %d (len %d)", content.Code, len(content.Body))
		}
		for _, want := range []string{"AVERY SAMPLE", "RILEY PLACEHOLDER", "4:26-cv-00001"} {
			if n := s.locate(docID, want); n < 1 {
				t.Fatalf("rendered Missouri caption PDF is missing %q", want)
			}
		}
		pc := s.op("page_count", map[string]any{"grant": docID})
		if pages, _ := pc["pageCount"].(float64); pages != 1 {
			t.Fatalf("rendered caption pageCount = %v, want 1", pc["pageCount"])
		}

		// The Eighth Circuit preview has no argument body to submit.
		brief := s.call("POST", "/api/templates/render", map[string]any{
			"court": "eighth-circuit/court-of-appeals", "doctype": "opening-brief", "part": "caption", "matter_id": s.matter,
			"fields": map[string]any{
				"case_number": "26-1234",
				"caption": []map[string]any{
					{"names": []string{"AVERY SAMPLE,"}, "designation": "Plaintiff Appellee,"},
					{"names": []string{"RILEY PLACEHOLDER,"}, "designation": "Defendant Appellant."},
				},
				"proceeding":          "Appeal from the United States District Court for the Eastern District of Missouri",
				"district_court_case": "4:26-cv-00001", "judge": "Hon. Example Judge", "brief_title": "Appellant's Opening Brief",
				"counsel": []map[string]any{{"names": []string{"Jordan Testwell"}, "lines": []string{"Example Law LLC"}}},
				"phone":   "(555) 555-0100", "signature": map[string]any{"signer": "Jordan Testwell", "for": "Appellant", "lines": []string{"Example Law LLC"}},
				"date": "December 18, 2026", "word_processor": "Typst", "typeface": "Times New Roman", "disclosure": "None.",
				"service": map[string]any{"certificate": true}, "authorities": map[string]any{},
			},
		}, http.StatusCreated)
		briefID, _ := brief["id"].(string)
		if briefID == "" || s.locate(briefID, "26-1234") < 1 {
			t.Fatalf("missing Eighth Circuit case number: %v", brief)
		}
		if n := s.op("page_count", map[string]any{"grant": briefID})["pageCount"]; n != float64(1) {
			t.Fatalf("Eighth Circuit preview pages = %v", n)
		}

		// Failure paths: unknown court and invalid part are rejected.
		badCourt := s.raw("POST", "/api/templates/render", mustJSONBytes(t, map[string]any{
			"court":   "no-such-court",
			"doctype": "complaint",
			"part":    "caption",
		}))
		if badCourt.Code < 400 || badCourt.Code >= 500 {
			t.Fatalf("render template with unknown court: status %d, want 4xx (%s)", badCourt.Code, badCourt.Body)
		}
		badPart := s.raw("POST", "/api/templates/render", mustJSONBytes(t, map[string]any{
			"court":   court,
			"doctype": "complaint",
			"part":    "body",
		}))
		if badPart.Code != http.StatusUnprocessableEntity {
			t.Fatalf("render template with invalid part: status %d, want 422 (%s)", badPart.Code, badPart.Body)
		}
	})
}

// MOD-PDF-18: the container runs as 65532 with network: [], starts the engine on demand
// and stops it after engine_idle_minutes, and the Trivy rule in PRD section 10 holds.
func TestMODPDF18_ContainerSecurityIdleStopAndTrivy(t *testing.T) {
	s := newSmoke(t)
	t.Run("MOD-PDF-18", func(t *testing.T) {
		s := s.sub(t)

		// Image default user and live container UID/GID are 65532.
		imgUser, err := dockerOut("inspect", "-f", "{{.Config.User}}", s.image)
		if err != nil {
			t.Fatalf("docker inspect user: %v: %s", err, imgUser)
		}
		if strings.TrimSpace(imgUser) != "65532:65532" {
			t.Fatalf("image Config.User = %q, want 65532:65532", strings.TrimSpace(imgUser))
		}
		uid, err := dockerOut("exec", s.container, "id", "-u")
		if err != nil || strings.TrimSpace(uid) != "65532" {
			t.Fatalf("container uid = %q (%v), want 65532", strings.TrimSpace(uid), err)
		}
		gid, err := dockerOut("exec", s.container, "id", "-g")
		if err != nil || strings.TrimSpace(gid) != "65532" {
			t.Fatalf("container gid = %q (%v), want 65532", strings.TrimSpace(gid), err)
		}

		// Manifest declares network: [].
		manifest, err := modulekit.ParseManifest(s.pkgFiles[modulekit.ManifestFile])
		if err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		if netList := modulekit.Network(manifest); len(netList) != 0 {
			t.Fatalf("manifest declares network access: %v, want []", netList)
		}

		// Engine is not running at startup (on-demand start).
		diagBefore := s.callAs(s.adminCtx, "GET", "/api/diagnostics", nil, http.StatusOK)
		answeringBefore, runningBefore := diagEngine(t, diagBefore)
		if !answeringBefore || runningBefore {
			t.Fatalf("initial diagnostics engine = (answering=%v, running=%v), want (true, false)", answeringBefore, runningBefore)
		}

		// Run one Stirling-backed operation so the engine starts on demand.
		src := s.publish(coretest.Attorney, "mod18-engine-trigger.pdf", textPDF("Sample v. Placeholder"))
		_ = s.tool("redact_terms", map[string]any{
			"input":       src,
			"output_name": "mod18-redacted.pdf",
			"terms":       []string{"Placeholder"},
		})
		diagNow := s.callAs(s.adminCtx, "GET", "/api/diagnostics", nil, http.StatusOK)
		answeringNow, runningNow := diagEngine(t, diagNow)
		if !answeringNow || !runningNow {
			t.Fatalf("post-op diagnostics engine = (answering=%v, running=%v), want (true, true)", answeringNow, runningNow)
		}

		// Failure path: engine_idle_minutes rejects non-positive values.
		prevCtx := s.ctx
		s.ctx = s.adminCtx
		badIdle := s.raw("PUT", "/api/settings", mustJSONBytes(t, map[string]any{"engine_idle_minutes": 0}))
		s.ctx = prevCtx
		if badIdle.Code != http.StatusUnprocessableEntity {
			t.Fatalf("PUT /api/settings engine_idle_minutes=0: status %d, want 422 (%s)", badIdle.Code, badIdle.Body)
		}

		// Lower engine_idle_minutes to 1 and wait (with no deadline) until the engine stops on idle.
		s.callAs(s.adminCtx, "PUT", "/api/settings", map[string]any{"engine_idle_minutes": 1}, http.StatusOK)
		defer s.callAs(s.adminCtx, "PUT", "/api/settings", map[string]any{"engine_idle_minutes": 15}, http.StatusOK)

		for {
			d := s.callAs(s.adminCtx, "GET", "/api/diagnostics", nil, http.StatusOK)
			answering, running := diagEngine(t, d)
			if !answering {
				t.Fatalf("raio-serverd stopped answering while waiting for engine idle stop: %v", d)
			}
			if !running {
				break
			}
			state, _ := dockerOut("inspect", "-f", "{{.State.Running}}", s.container)
			if strings.TrimSpace(state) != "true" {
				t.Fatalf("module container stopped while waiting for engine idle stop")
			}
			time.Sleep(idlePoll)
		}

		// Trivy rule in PRD section 10: the image has no HIGH or CRITICAL finding, with or
		// without a fixed version, and nothing is filtered out of the scan.
		if os.Getenv("CI") != "" && os.Getenv("TRIVY_IMAGE") == "" {
			t.Fatal("TRIVY_IMAGE is not set in CI; cannot verify PRD section 10 Trivy rule")
		}
		if os.Getenv("TRIVY_IMAGE") != "" {
			script := filepath.Join("..", "..", "scripts", "ci", "trivy-high-critical.sh")
			out, err := exec.Command("bash", script, s.image).CombinedOutput()
			if err != nil {
				t.Fatalf("image has HIGH or CRITICAL Trivy findings, or could not be scanned (PRD section 10): %v\n%s", err, string(out))
			}
			if !strings.Contains(string(out), "PASS: "+s.image+": 0 HIGH, 0 CRITICAL") {
				t.Fatalf("trivy-high-critical.sh did not report a clean scan (PRD section 10):\n%s", string(out))
			}
		}
	})
}

// --- helpers for real-engine acceptance tests ---

// rasterizePDF renders src into an image-only PDF using Ghostscript inside the already
// running module container (UID 65532, scratch files under /tmp/claude-pdf-*). It calls the
// payload's Ghostscript by path: the image has no gs on PATH.
func rasterizePDF(t *testing.T, containerName string, src []byte) []byte {
	t.Helper()
	cmd := exec.Command("docker", "exec", "-i", containerName, "sh", "-eu", "-c",
		`in=$(mktemp /tmp/claude-pdf-in-XXXXXX.pdf); out=$(mktemp /tmp/claude-pdf-out-XXXXXX.pdf); trap 'rm -f "$in" "$out"' EXIT; cat > "$in"; /usr/lib/togavsu-pdf/payload/ocr/gs/bin/gs -q -dBATCH -dNOPAUSE -sDEVICE=pdfimage8 -r200 -sOutputFile="$out" "$in"; cat "$out"`)
	cmd.Stdin = bytes.NewReader(src)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("rasterize PDF with gs: %v: %s", err, stderr.String())
	}
	out := stdout.Bytes()
	if !bytes.HasPrefix(out, []byte("%PDF-")) {
		t.Fatalf("rasterized PDF does not start with %%PDF- (len %d)", len(out))
	}
	return out
}

// oversizedPDF builds a valid multi-page synthetic PDF whose pages each contain
// searchable text plus an incompressible DeviceRGB image of width x height pixels.
func oversizedPDF(t *testing.T, pages, width, height int) []byte {
	t.Helper()
	var kids strings.Builder
	for i := 0; i < pages; i++ {
		if i > 0 {
			kids.WriteByte(' ')
		}
		fmt.Fprintf(&kids, "%d 0 R", 4+3*i)
	}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, 3+3*pages)
	writeObj := func(obj []byte) {
		offsets = append(offsets, buf.Len())
		buf.Write(obj)
	}

	writeObj([]byte("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n"))
	writeObj([]byte(fmt.Sprintf("2 0 obj\n<< /Type /Pages /Kids [%s] /Count %d >>\nendobj\n", kids.String(), pages)))
	writeObj([]byte("3 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n"))

	imgLen := width * height * 3
	for i := 0; i < pages; i++ {
		pageObj := 4 + 3*i
		contentObj := 5 + 3*i
		imageObj := 6 + 3*i

		writeObj([]byte(fmt.Sprintf(
			"%d 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> /XObject << /Im1 %d 0 R >> >> /Contents %d 0 R >>\nendobj\n",
			pageObj, imageObj, contentObj,
		)))

		content := fmt.Sprintf(
			"BT\n/F1 12 Tf\n72 720 Td\n(Sample v. Placeholder page %d of %d) Tj\nET\nq 100 0 0 70 72 600 cm /Im1 Do Q\n",
			i+1, pages,
		)
		writeObj([]byte(fmt.Sprintf("%d 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", contentObj, len(content), content)))

		raw := make([]byte, imgLen)
		if _, err := rand.Read(raw); err != nil {
			t.Fatal(err)
		}
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Length %d >>\nstream\n",
			imageObj, width, height, imgLen)
		buf.Write(raw)
		buf.WriteString("\nendstream\nendobj\n")
	}

	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return buf.Bytes()
}

func parseAPIError(t *testing.T, body string) (code, msg string) {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("error body is not JSON: %v (%s)", err, body)
	}
	return env.Error.Code, env.Error.Message
}

func diagEngine(t *testing.T, diag map[string]any) (answering, running bool) {
	t.Helper()
	eng, ok := diag["engine"].(map[string]any)
	if !ok {
		t.Fatalf("diagnostics missing engine object: %v", diag)
	}
	answering, _ = eng["answering"].(bool)
	running, _ = eng["running"].(bool)
	return answering, running
}
