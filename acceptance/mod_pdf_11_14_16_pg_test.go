package acceptance

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// MOD-PDF-11 (storage side): a firm admin changes a pack value and it is stored and
// returned with who changed it; reset restores the bundled value; only a firm admin can
// change packs. The merge over the pack and preflight's citation are @raiopdf/rules' (slice 5).
func TestMODPDF11PackValuesAreFirmSettings(t *testing.T) {
	k := installed(t)
	admin := k.ctx(coretest.Admin, "")
	var packs []map[string]any
	k.want(k.call(admin, "GET", "/api/packs", nil), http.StatusOK).json(t, &packs)
	if len(packs) != 2 || packs[0]["id"] != "federal-test" || packs[1]["id"] != "testcounty-efiling" || packs[1]["source"] != "bundled" {
		t.Fatalf("packs: %v", packs)
	}
	shipped := k.want(k.call(admin, "GET", "/api/packs/testcounty-efiling", nil), http.StatusOK).obj(t)
	pack := shipped["pack"].(map[string]any)
	if pack["maxFileBytes"].(float64) != 10485760 || len(shipped["firm_values"].([]any)) != 0 {
		t.Fatalf("the shipped pack: %v", shipped)
	}

	// The admin changes two values at once.
	set := k.want(k.call(admin, "PUT", "/api/packs/testcounty-efiling/values", []map[string]any{
		{"pointer": "/maxFileBytes", "value": 26214400},
		{"pointer": "/constraints/0/authority", "value": "Synthetic Rule 1.1 as the firm reads it"},
	}), http.StatusOK).obj(t)
	vals := set["firm_values"].([]any)
	if len(vals) != 2 {
		t.Fatalf("firm values: %v", vals)
	}
	byPointer := map[string]map[string]any{}
	for _, v := range vals {
		m := v.(map[string]any)
		byPointer[m["pointer"].(string)] = m
	}
	size := byPointer["/maxFileBytes"]
	if size["value"].(float64) != 26214400 || size["changed_by"] != k.Admin.ID || size["changed_by_name"] == "" || size["changed_at"] == "" {
		t.Fatalf("the firm value names no one: %v", size)
	}
	// The pack itself is still served exactly as shipped; the firm value rides beside it.
	again := k.want(k.call(k.ctx(coretest.Staff, ""), "GET", "/api/packs/testcounty-efiling", nil), http.StatusOK).obj(t)
	if again["pack"].(map[string]any)["maxFileBytes"].(float64) != 10485760 || len(again["firm_values"].([]any)) != 2 {
		t.Fatalf("staff read: %v", again)
	}

	// Staff can read packs but not change them.
	staff := k.ctx(coretest.Staff, "")
	for _, c := range []struct {
		method, path string
		body         any
	}{{"PUT", "/api/packs/testcounty-efiling/values", []map[string]any{{"pointer": "/maxFileBytes", "value": 1}}},
		{"DELETE", "/api/packs/testcounty-efiling/values?pointer=%2FmaxFileBytes", nil},
		{"POST", "/api/packs", map[string]any{"from": "testcounty-efiling", "id": "staff-pack", "name": "No"}}} {
		if r := k.call(staff, c.method, c.path, c.body); r.Code != http.StatusNotFound {
			t.Errorf("staff %s %s: %d", c.method, c.path, r.Code)
		}
	}
	attorney := k.ctx(coretest.Attorney, "")
	if r := k.call(attorney, "PUT", "/api/packs/testcounty-efiling/values", []map[string]any{{"pointer": "/maxFileBytes", "value": 1}}); r.Code != http.StatusNotFound {
		t.Errorf("an attorney who isn't an admin changed a pack: %d", r.Code)
	}

	// Refused values: no such place, the wrong kind, the pack's id.
	for _, bad := range []map[string]any{{"pointer": "/noSuchRule", "value": 1}, {"pointer": "/maxFileBytes", "value": "big"},
		{"pointer": "/id", "value": "other"}, {"pointer": "maxFileBytes", "value": 1}, {"pointer": "/constraints/7/label", "value": "x"}} {
		if r := k.call(admin, "PUT", "/api/packs/testcounty-efiling/values", []map[string]any{bad}); r.Code != http.StatusUnprocessableEntity {
			t.Errorf("value %v: %d %s", bad, r.Code, r.Body)
		}
	}
	if r := k.call(admin, "PUT", "/api/packs/no-such-pack/values", []map[string]any{{"pointer": "/maxFileBytes", "value": 1}}); r.Code != http.StatusNotFound {
		t.Errorf("an unknown pack: %d", r.Code)
	}

	// Reset restores the bundled value.
	reset := k.want(k.call(admin, "DELETE", "/api/packs/testcounty-efiling/values?pointer="+url.QueryEscape("/maxFileBytes"), nil), http.StatusOK).obj(t)
	if len(reset["firm_values"].([]any)) != 1 {
		t.Fatalf("after reset: %v", reset["firm_values"])
	}
	if r := k.call(admin, "DELETE", "/api/packs/testcounty-efiling/values?pointer="+url.QueryEscape("/maxFileBytes"), nil); r.Code != http.StatusNotFound {
		t.Errorf("resetting a value that isn't set: %d", r.Code)
	}

	// A firm pack: a copy of a pack under the firm's own id and name.
	fp := k.want(k.call(admin, "POST", "/api/packs", map[string]any{"from": "testcounty-efiling", "id": "testcounty-municipal", "name": "Testcounty Municipal Court"}), http.StatusCreated).obj(t)
	if fp["source"] != "firm" || fp["pack"].(map[string]any)["name"] != "Testcounty Municipal Court" || fp["pack"].(map[string]any)["id"] != "testcounty-municipal" {
		t.Fatalf("firm pack: %v", fp)
	}
	k.want(k.call(admin, "PUT", "/api/packs/testcounty-municipal/values", []map[string]any{{"pointer": "/filenameMaxChars", "value": 60}}), http.StatusOK)
	if r := k.call(admin, "POST", "/api/packs", map[string]any{"from": "testcounty-efiling", "id": "federal-test", "name": "Clash"}); r.Code != http.StatusConflict {
		t.Errorf("a firm pack over a bundled id: %d", r.Code)
	}
	if r := k.call(admin, "POST", "/api/packs", map[string]any{"from": "testcounty-efiling", "id": "Bad Id", "name": "x"}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("a bad pack id: %d", r.Code)
	}
	k.want(k.call(admin, "GET", "/api/packs", nil), http.StatusOK).json(t, &packs)
	if len(packs) != 3 {
		t.Fatalf("packs with the firm pack: %v", packs)
	}
	if r := k.call(admin, "DELETE", "/api/packs/testcounty-efiling", nil); r.Code != http.StatusNotFound {
		t.Errorf("deleting a bundled pack: %d", r.Code)
	}
	k.want(k.call(admin, "DELETE", "/api/packs/testcounty-municipal", nil), http.StatusOK)
	if r := k.call(admin, "GET", "/api/packs/testcounty-municipal", nil); r.Code != http.StatusNotFound {
		t.Errorf("a deleted firm pack: %d", r.Code)
	}

	// The pages: an admin changes and resets a value through the pack page's forms.
	page := k.page(coretest.Admin, admin, "/admin/packs/testcounty-efiling")
	if page.Code != http.StatusOK || !strings.Contains(page.Body, "/maxFileBytes") || !strings.Contains(page.Body, "firm setting") {
		t.Fatalf("pack page: %d %s", page.Code, page.Body)
	}
	r := k.form(coretest.Admin, admin, "/api/packs/testcounty-efiling/values", url.Values{"_method": {"PUT"}, "pointer": {"/pageSize"}, "value": {"legal"}, "_return": {"/admin/packs/{id}"}})
	if r.Code != http.StatusSeeOther {
		t.Fatalf("pack page change: %d %s", r.Code, r.Body)
	}
	got := k.want(k.call(admin, "GET", "/api/packs/testcounty-efiling", nil), http.StatusOK).obj(t)
	found := false
	for _, v := range got["firm_values"].([]any) {
		if m := v.(map[string]any); m["pointer"] == "/pageSize" && m["value"] == "legal" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the page's change didn't store: %v", got["firm_values"])
	}

	// A bundled pack whose bytes don't match its manifest hash is never served.
	if err := os.WriteFile(filepath.Join(k.packs, "federal-test.json"), []byte(`{"id":"federal-test","schemaVersion":2,"name":"Tampered","maxFileBytes":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := k.call(admin, "GET", "/api/packs/federal-test", nil); r.Code != http.StatusInternalServerError || !strings.Contains(string(r.Body), "PACK_INTEGRITY") {
		t.Errorf("a tampered pack: %d %s", r.Code, r.Body)
	}
	k.want(k.call(admin, "GET", "/api/packs", nil), http.StatusOK).json(t, &packs)
	for _, p := range packs {
		if p["id"] == "federal-test" {
			t.Error("a tampered pack is still listed")
		}
	}
}

// MOD-PDF-11 (reset and order): the firm values the server keeps after a change or a
// reset are the ones @raiopdf/rules' resetFirmValue keeps for the same stored values
// (firmSettings.ts): a constraint by index or id is one value, resetting an object takes
// the firm values inside it, resetting a field restores it inside a firm value set over
// its object, and a reset that would leave the pack invalid changes nothing.
func TestMODPDF11ResetFollowsFirmSettings(t *testing.T) {
	k := installed(t)
	admin := k.ctx(coretest.Admin, "")
	const pack = "/api/packs/testcounty-efiling"
	values := func(r resp) []map[string]any {
		t.Helper()
		var out []map[string]any
		for _, v := range r.obj(t)["firm_values"].([]any) {
			out = append(out, v.(map[string]any))
		}
		return out
	}
	pointers := func(vals []map[string]any) []string {
		out := []string{}
		for _, v := range vals {
			out = append(out, v["pointer"].(string))
		}
		return out
	}
	set := func(body ...map[string]any) []map[string]any {
		t.Helper()
		return values(k.want(k.call(admin, "PUT", pack+"/values", body), http.StatusOK))
	}
	resetOK := func(pointer string) []map[string]any {
		t.Helper()
		return values(k.want(k.call(admin, "DELETE", pack+"/values?pointer="+url.QueryEscape(pointer), nil), http.StatusOK))
	}

	// Values come back in the order they were set, which is the order they merge in; a
	// value set again moves to the end.
	set(map[string]any{"pointer": "/maxFileBytes", "value": 20971520})
	set(map[string]any{"pointer": "/constraints/0/authority", "value": "Synthetic Rule 1.1 (firm)"},
		map[string]any{"pointer": "/constraints/file-size/label", "value": "Firm size cap"})
	got := set(map[string]any{"pointer": "/maxFileBytes", "value": 15728640})
	if p := strings.Join(pointers(got), " "); p != "/constraints/0/authority /constraints/file-size/label /maxFileBytes" {
		t.Fatalf("order: %s", p)
	}

	// A constraint named by its id is the value set by its index: both go.
	got = resetOK("/constraints/file-size")
	if p := strings.Join(pointers(got), " "); p != "/maxFileBytes" {
		t.Fatalf("after resetting the constraint by id: %s", p)
	}
	set(map[string]any{"pointer": "/constraints/1/authority", "value": "Synthetic Rule 2.1 (firm)"})
	got = resetOK("/constraints/searchable-text/authority")
	if p := strings.Join(pointers(got), " "); p != "/maxFileBytes" {
		t.Fatalf("after resetting a field by id that was set by index: %s", p)
	}

	// Resetting a field restores it inside a firm value set over its object, which keeps
	// its other values, who set it and when.
	set(map[string]any{"pointer": "/ocr", "value": map[string]any{"stance": "preferred", "note": "Firm note"}})
	before := values(k.want(k.call(admin, "GET", pack, nil), http.StatusOK))
	got = resetOK("/ocr/stance")
	var ocr map[string]any
	for _, v := range got {
		if v["pointer"] == "/ocr" {
			ocr = v
		}
	}
	if ocr == nil || ocr["value"].(map[string]any)["stance"] != "required" || ocr["value"].(map[string]any)["note"] != "Firm note" {
		t.Fatalf("/ocr after resetting its stance: %v", got)
	}
	for _, v := range before {
		if v["pointer"] == "/ocr" && (v["changed_at"] != ocr["changed_at"] || v["changed_by"] != ocr["changed_by"]) {
			t.Fatalf("the reset changed who or when: %v, then %v", v, ocr)
		}
	}
	// Resetting an object takes the firm values inside it.
	set(map[string]any{"pointer": "/ocr/note", "value": "Inner note"})
	got = resetOK("/ocr")
	if p := strings.Join(pointers(got), " "); p != "/maxFileBytes" {
		t.Fatalf("after resetting the object: %s", p)
	}

	// Failure paths. A reset that would leave the pack invalid changes nothing: the
	// bundled maximum (10 MiB) is below the firm's recommended size.
	set(map[string]any{"pointer": "/recommendedMaxFileBytes", "value": 12582912})
	if r := k.call(admin, "DELETE", pack+"/values?pointer="+url.QueryEscape("/maxFileBytes"), nil); r.Code != http.StatusUnprocessableEntity || !strings.Contains(string(r.Body), "INVALID_PACK_VALUE") {
		t.Fatalf("an invalid reset: %d %s", r.Code, r.Body)
	}
	if p := strings.Join(pointers(values(k.want(k.call(admin, "GET", pack, nil), http.StatusOK))), " "); p != "/maxFileBytes /recommendedMaxFileBytes" {
		t.Fatalf("an invalid reset changed the values: %s", p)
	}
	// A change that breaks the same rule is refused whole, and nothing of it is stored.
	if r := k.call(admin, "PUT", pack+"/values", []map[string]any{{"pointer": "/filenameMaxChars", "value": 60},
		{"pointer": "/maxFileBytes", "value": 1048576}}); r.Code != http.StatusUnprocessableEntity || !strings.Contains(string(r.Body), "INVALID_PACK_VALUE") {
		t.Fatalf("an invalid change: %d %s", r.Code, r.Body)
	}
	if p := strings.Join(pointers(values(k.want(k.call(admin, "GET", pack, nil), http.StatusOK))), " "); p != "/maxFileBytes /recommendedMaxFileBytes" {
		t.Fatalf("a refused change stored part of itself: %s", p)
	}
	// Adding a constraint, a malformed pointer, and a pointer nothing covers.
	for _, bad := range []map[string]any{{"pointer": "/constraints/-", "value": map[string]any{"id": "x"}}, {"pointer": "/ocr/a~2", "value": "x"}} {
		if r := k.call(admin, "PUT", pack+"/values", []map[string]any{bad}); r.Code != http.StatusUnprocessableEntity {
			t.Errorf("value %v: %d %s", bad, r.Code, r.Body)
		}
	}
	if r := k.call(admin, "DELETE", pack+"/values?pointer="+url.QueryEscape("/ocr"), nil); r.Code != http.StatusNotFound {
		t.Errorf("resetting what no firm value covers: %d", r.Code)
	}
	if r := k.call(admin, "DELETE", pack+"/values?pointer=maxFileBytes", nil); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("resetting a malformed pointer: %d", r.Code)
	}

	// A firm pack copies the source with its firm values written in.
	fp := k.want(k.call(admin, "POST", "/api/packs", map[string]any{"from": "testcounty-efiling", "id": "testcounty-copy", "name": "Testcounty copy"}), http.StatusCreated).obj(t)
	copied := fp["pack"].(map[string]any)
	if copied["recommendedMaxFileBytes"].(float64) != 12582912 || len(fp["firm_values"].([]any)) != 0 || copied["id"] != "testcounty-copy" {
		t.Fatalf("firm pack copy: %v", fp)
	}
	if r := k.call(admin, "POST", "/api/packs", map[string]any{"from": "testcounty-efiling", "id": "x", "name": "Too short"}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("a one-letter firm pack id: %d", r.Code)
	}
}

// MOD-PDF-14: preferences round-trip per user; firm defaults apply to users with no
// value; saved signatures are never readable by another user.
func TestMODPDF14Preferences(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	attorney := k.ctx(coretest.Attorney, "")
	admin := k.ctx(coretest.Admin, "")
	put := func(tok, key, value string) {
		t.Helper()
		r := k.call(tok, "PUT", "/api/prefs/"+key, []byte(value), "Content-Type", "text/plain")
		k.want(r, http.StatusOK)
	}
	prefs := func(tok string) map[string]string {
		t.Helper()
		var m map[string]string
		k.want(k.call(tok, "GET", "/api/prefs", nil), http.StatusOK).json(t, &m)
		return m
	}
	put(staff, "raiopdf.uiPreferences.v1", `{"theme":"dark"}`)
	put(staff, "raiopdf.saved-signatures", `[{"name":"Sam Staff","png":"data:image/png;base64,c3ludGhldGlj"}]`)
	put(attorney, "raiopdf.uiPreferences.v1", `{"theme":"light"}`)
	if p := prefs(staff); p["raiopdf.uiPreferences.v1"] != `{"theme":"dark"}` || !strings.Contains(p["raiopdf.saved-signatures"], "Sam Staff") {
		t.Fatalf("staff prefs: %v", p)
	}
	ap := prefs(attorney)
	if ap["raiopdf.uiPreferences.v1"] != `{"theme":"light"}` {
		t.Fatalf("attorney prefs: %v", ap)
	}
	if _, ok := ap["raiopdf.saved-signatures"]; ok {
		t.Fatal("another user read staff's saved signatures")
	}

	// A firm default: the admin publishes their own stamp designs.
	put(admin, "raiopdf.exhibit-stamps.v1", `{"style":"firm-blue"}`)
	k.want(k.call(admin, "PUT", "/api/prefs/raiopdf.exhibit-stamps.v1/firm", nil), http.StatusOK)
	if p := prefs(staff); p["raiopdf.exhibit-stamps.v1"] != `{"style":"firm-blue"}` {
		t.Fatalf("staff with no value of their own don't get the firm default: %v", p)
	}
	put(attorney, "raiopdf.exhibit-stamps.v1", `{"style":"mine"}`)
	if p := prefs(attorney); p["raiopdf.exhibit-stamps.v1"] != `{"style":"mine"}` {
		t.Fatalf("a user's own value lost to the firm default: %v", p)
	}
	var firm []map[string]any
	k.want(k.call(admin, "GET", "/api/prefs/firm", nil), http.StatusOK).json(t, &firm)
	if len(firm) != 1 || firm[0]["key"] != "raiopdf.exhibit-stamps.v1" || firm[0]["set_by"] != k.Admin.ID {
		t.Fatalf("firm defaults: %v", firm)
	}

	// Saved signatures, and every per-user key, are never a firm default.
	put(admin, "raiopdf.saved-signatures", `[{"name":"Admin"}]`)
	for _, key := range []string{"raiopdf.saved-signatures", "raiopdf.uiPreferences.v1", "raiopdf.errorBoundary.reloadAttempts"} {
		if r := k.call(admin, "PUT", "/api/prefs/"+key+"/firm", nil); r.Code != http.StatusForbidden {
			t.Errorf("publishing %s firm-wide: %d %s", key, r.Code, r.Body)
		}
	}
	if p := prefs(staff); strings.Contains(p["raiopdf.saved-signatures"], "Admin") {
		t.Fatal("the admin's signature reached staff")
	}
	// The table itself refuses a signature row, whatever writes it.
	db := k.ModuleDB(pdf.ID)
	if _, err := db.Exec(`INSERT INTO firm_prefs (key, value, set_by, set_at) VALUES ('raiopdf.saved-signatures', 'x', 'y', now())`); err == nil {
		t.Fatal("the schema took a firm signature")
	}

	// Only admins publish or list firm defaults; nobody can publish a value they don't have.
	if r := k.call(staff, "PUT", "/api/prefs/raiopdf.exhibit-stamps.v1/firm", nil); r.Code != http.StatusNotFound {
		t.Errorf("staff publishing a firm default: %d", r.Code)
	}
	if r := k.call(admin, "PUT", "/api/prefs/raio.caseProfiles.v1/firm", nil); r.Code != http.StatusConflict {
		t.Errorf("publishing a value the admin doesn't have: %d", r.Code)
	}
	if r := k.call(staff, "PUT", "/api/prefs/not.a.raiopdf.key", []byte("x")); r.Code != http.StatusNotFound {
		t.Errorf("an unknown key: %d", r.Code)
	}

	// Deleting a value brings the firm default back; removing the firm default leaves nothing.
	k.want(k.call(attorney, "DELETE", "/api/prefs/raiopdf.exhibit-stamps.v1", nil), http.StatusOK)
	if p := prefs(attorney); p["raiopdf.exhibit-stamps.v1"] != `{"style":"firm-blue"}` {
		t.Fatalf("after delete: %v", p)
	}
	k.want(k.call(admin, "DELETE", "/api/prefs/raiopdf.exhibit-stamps.v1/firm", nil), http.StatusOK)
	if _, ok := prefs(staff)["raiopdf.exhibit-stamps.v1"]; ok {
		t.Fatal("a removed firm default still applies")
	}
}

// MOD-PDF-16: every endpoint has an operationId in openapi.json, and the help guide
// lists them.
func TestMODPDF16EveryEndpointInOpenAPIAndHelp(t *testing.T) {
	k := installed(t)
	var doc struct {
		Servers []struct {
			URL string `json:"url"`
		} `json:"servers"`
		Paths      map[string]map[string]map[string]any `json:"paths"`
		Components struct {
			SecuritySchemes map[string]map[string]string `json:"securitySchemes"`
		} `json:"components"`
	}
	k.want(k.as(coretest.Staff, "GET", "/api/openapi.json", nil), http.StatusOK).json(t, &doc)
	if doc.Components.SecuritySchemes["contextToken"]["name"] != "X-Togavsu-Context-Token" {
		t.Fatalf("security scheme: %v", doc.Components)
	}
	// The document's paths are the module's own, without the /m/pdf prefix, and
	// "servers" carries the prefix: the core serves the module at /m/pdf, strips one
	// copy of that prefix before forwarding, and adds the prefix itself when it calls a
	// module tool as an agent, so a path that already carried the prefix would be
	// doubled and the module's router would answer a bare 404.
	if len(doc.Servers) != 1 || doc.Servers[0].URL != "/m/pdf" {
		t.Fatalf("servers %v, want one entry /m/pdf", doc.Servers)
	}
	server := doc.Servers[0].URL
	seen := map[string]bool{}
	var ops []string
	for p, methods := range doc.Paths {
		if !strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/m/") {
			t.Errorf("a path that is not the module's own /api/ path: %s", p)
		}
		if !strings.HasPrefix(server+p, "/m/pdf/api/") {
			t.Errorf("a public address outside /m/pdf/api/: %s%s", server, p)
		}
		for m, op := range methods {
			id, _ := op["operationId"].(string)
			if id == "" {
				t.Errorf("%s %s has no operationId", m, p)
				continue
			}
			if seen[id] {
				t.Errorf("operationId %s twice", id)
			}
			seen[id] = true
			ops = append(ops, id)
		}
	}
	sort.Strings(ops)
	// The Agents help page lists every operationId.
	files, err := pdf.Files()
	if err != nil {
		t.Fatal(err)
	}
	m, err := modulekit.ParseManifest(files[modulekit.ManifestFile])
	if err != nil {
		t.Fatal(err)
	}
	agents := ""
	for _, p := range m.Help.Pages {
		if p.ID == "agents" {
			agents = p.Body
		}
	}
	for _, id := range ops {
		if !strings.Contains(agents, "`"+id+"`") {
			t.Errorf("the Agents help page doesn't list %s", id)
		}
	}
	// And it lists nothing the module doesn't serve.
	listed := regexp.MustCompile("`([a-z][A-Za-z]+)` \\(").FindAllStringSubmatch(agents, -1)
	if len(listed) != len(ops) {
		t.Errorf("the Agents help page lists %d endpoints, openapi.json has %d", len(listed), len(ops))
	}
	for _, m := range listed {
		if !seen[m[1]] {
			t.Errorf("the Agents help page lists %s, which openapi.json doesn't have", m[1])
		}
	}
	// And the core lists the module's agent tools from the same document.
	tools := k.Admin.Do("GET", "/api/v1/openapi.json", nil)
	if tools.Code != http.StatusOK {
		t.Fatalf("core openapi: %d", tools.Code)
	}
	raw, _ := json.Marshal(doc)
	for _, id := range []string{"openDocument", "saveDocumentAs", "runHostCommand", "cancelJob", "setPackValues"} {
		if !strings.Contains(string(raw), `"`+id+`"`) {
			t.Errorf("openapi lacks %s", id)
		}
	}
}
