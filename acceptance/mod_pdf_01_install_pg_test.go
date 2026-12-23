package acceptance

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// pagePaths are the module's pages; every API endpoint comes from openapi.json.
var pagePaths = []string{"/home", "/matter", "/matter/tools", "/admin", "/admin/packs", "/admin/packs/testcounty-efiling",
	"/admin/firm-defaults", "/admin/diagnostics", "/app/", "/app/some/route"}

// MOD-PDF-01: the package installs on the pinned core with every scope approved;
// accountants and clients get 404 on every page and endpoint.
func TestMODPDF01InstallsWithEveryScopeApproved(t *testing.T) {
	k := installed(t)
	mod := k.Admin.Must(http.StatusOK, "GET", "/api/v1/modules/"+pdf.ID, nil).JSON
	perms, _ := mod["permissions"].([]any)
	want := map[string]bool{"matters:read": false, "files:read": false, "files:write": false, "settings:read": false,
		"module_settings:write": false, "users:directory": false}
	for _, p := range perms {
		m := p.(map[string]any)
		scope, _ := m["scope"].(string)
		if _, ok := want[scope]; !ok {
			t.Errorf("the module asks for a scope the PRD doesn't name: %s", scope)
			continue
		}
		raw, _ := json.Marshal(m)
		if !strings.Contains(string(raw), "approved") {
			t.Errorf("%s is not approved: %s", scope, raw)
		}
		want[scope] = true
	}
	for s, seen := range want {
		if !seen {
			t.Errorf("the module doesn't ask for %s", s)
		}
	}
	if !k.SchemaExists(pdf.ID) {
		t.Fatal("no module schema after install")
	}
	// The home tab draws the module's page for staff.
	page := k.Tab(coretest.Staff, pdf.ID, "home", "")
	if page.Code != http.StatusOK || !strings.Contains(page.Body, "Open a matter file") {
		t.Fatalf("home tab for staff: %d %s", page.Code, page.Body)
	}
	app := k.Tab(coretest.Staff, pdf.ID, "app", "")
	if app.Code != http.StatusOK || !strings.Contains(app.Body, "RaioPDF") {
		t.Fatalf("app tab: %d %s", app.Code, app.Body)
	}
	matter := k.Tab(coretest.Attorney, pdf.ID, "matter", k.Open)
	if matter.Code != http.StatusOK || !strings.Contains(matter.Body, "PDFs on this matter") {
		t.Fatalf("matter tab: %d %s", matter.Code, matter.Body)
	}
}

func TestMODPDF01AccountantAndClientGet404Everywhere(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	doc := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "sample.pdf", synthPDF(2, "Sample v. Placeholder"), false))
	var api struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	k.want(k.call(staff, "GET", "/api/openapi.json", nil), http.StatusOK).json(t, &api)
	if len(api.Paths) == 0 {
		t.Fatal("empty openapi")
	}
	for _, who := range []string{coretest.Accountant, coretest.ClientRole} {
		tok := k.ctx(who, "")
		if tok == "" {
			t.Fatalf("the core issued no context token to %s; the module's own refusal can't be checked", who)
		}
		for p, ops := range api.Paths {
			path := strings.TrimPrefix(p, "/m/"+pdf.ID)
			path = strings.NewReplacer("{id}", doc["id"].(string), "{matter_id}", k.Open, "{upload_id}", "00000000-0000-7000-8000-000000000000",
				"{command}", "path_ops_status", "{key}", "raiopdf.uiPreferences.v1", "{tool}", "pdf_page_count", "{op}", "status").Replace(path)
			for method := range ops {
				r := k.call(tok, strings.ToUpper(method), path, map[string]any{})
				if r.Code != http.StatusNotFound {
					t.Errorf("%s %s %s: %d, want 404: %s", who, method, path, r.Code, r.Body)
				}
			}
		}
		for _, p := range pagePaths {
			if r := k.call(tok, "GET", p, nil); r.Code != http.StatusNotFound {
				t.Errorf("%s page %s: %d, want 404", who, p, r.Code)
			}
		}
		if r := k.call(tok, "POST", "/api/engine/api/v1/general/rotate-pdf", []byte("%PDF-1.7")); r.Code != http.StatusNotFound {
			t.Errorf("%s engine proxy: %d, want 404", who, r.Code)
		}
		if r := k.call(tok, "GET", "/api/openapi.json", nil); r.Code != http.StatusNotFound {
			t.Errorf("%s openapi: %d, want 404", who, r.Code)
		}
	}
	// The firm's roles reach the same endpoints.
	for _, who := range []string{coretest.Admin, coretest.Attorney, coretest.Staff} {
		if r := k.as(who, "GET", "/api/prefs", nil); r.Code != http.StatusOK {
			t.Errorf("%s prefs: %d %s", who, r.Code, r.Body)
		}
		if r := k.as(who, "GET", "/home", nil); r.Code != http.StatusOK {
			t.Errorf("%s home: %d", who, r.Code)
		}
	}
	// No token at all: 401, never a page.
	if r := k.call("", "GET", "/api/documents", nil); r.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", r.Code)
	}
	// Admin pages stay admin-only: staff get 404 too.
	staffTok := k.ctx(coretest.Staff, "")
	for _, p := range []string{"/admin", "/admin/packs", "/admin/diagnostics", "/api/settings", "/api/diagnostics", "/api/prefs/firm"} {
		if r := k.call(staffTok, "GET", p, nil); r.Code != http.StatusNotFound {
			t.Errorf("staff %s: %d, want 404", p, r.Code)
		}
	}
	if r := k.as(coretest.Admin, "GET", "/admin/diagnostics", nil); r.Code != http.StatusOK || !strings.Contains(string(r.Body), "0.15.1") {
		t.Errorf("admin diagnostics: %d %s", r.Code, r.Body)
	}
}

// The core reads openapi.json with no viewer to list the module's tools.
func TestOpenAPIServedWithoutAViewer(t *testing.T) {
	k := installed(t)
	r := k.call("", "GET", "/api/openapi.json", nil)
	if r.Code != http.StatusOK || !strings.Contains(string(r.Body), "openDocument") {
		t.Fatalf("openapi without a viewer: %d %s", r.Code, r.Body)
	}
}
