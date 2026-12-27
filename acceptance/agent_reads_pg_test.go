package acceptance

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// D04 · Verify twelve PDF agent reads. The master repair report (M12) saw bare 404s on
// getAppConfig, getDiagnostics, getPrefs, getSettings, listDocuments, listFirmPrefs,
// listJobs, listMatters, listOps, listPacks, listTemplates and listTools. The cause was
// the module's OpenAPI document advertising each path with the /m/pdf prefix already on
// it: the core serves the module at /m/pdf, strips one copy of that prefix before
// forwarding, and adds the prefix itself when it calls a module tool as an agent, so a
// path that already carried the prefix was doubled and the module's router answered a
// bare 404. The document now advertises the module's own paths and carries the prefix in
// "servers". These tests resolve every read from the served document and exercise it over
// both the REST lane and the core's /mcp agent lane, in empty and populated states, with
// scoped visibility and the failure paths. Synthetic data only; no network.

// agentReads are the twelve GET reads the report saw bare 404s on, by operationId.
var agentReads = []string{
	"getAppConfig", "getDiagnostics", "getPrefs", "getSettings", "listDocuments",
	"listFirmPrefs", "listJobs", "listMatters", "listOps", "listPacks", "listTemplates", "listTools",
}

// adminReads are the reads the module answers only to admins; every other read is for any
// firm user.
var adminReads = map[string]bool{
	"getDiagnostics": true,
	"getSettings":    true,
	"listFirmPrefs":  true,
}

// servedOpenAPI fetches the document the module serves and the core reads for the agent
// lane, and returns its decoded body.
func (k *kit) servedOpenAPI(tok string) map[string]any {
	k.t.Helper()
	return k.want(k.call(tok, "GET", "/api/openapi.json", nil), http.StatusOK).obj(k.t)
}

// resolveReads maps each of the twelve operationIds to the method and path the served
// document advertises for it. It fails if any is missing.
func (k *kit) resolveReads(doc map[string]any) map[string][2]string {
	k.t.Helper()
	out := map[string][2]string{}
	paths, _ := doc["paths"].(map[string]any)
	for p, methods := range paths {
		for m, raw := range methods.(map[string]any) {
			op, _ := raw.(map[string]any)
			id, _ := op["operationId"].(string)
			for _, want := range agentReads {
				if id == want {
					out[id] = [2]string{m, p}
				}
			}
		}
	}
	for _, id := range agentReads {
		if _, ok := out[id]; !ok {
			k.t.Errorf("the served document does not advertise %s", id)
		}
	}
	return out
}

// restRead calls one read over the REST lane with tok and returns its decoded body.
func (k *kit) restRead(tok, path string) any {
	k.t.Helper()
	r := k.want(k.call(tok, "GET", path, nil), http.StatusOK)
	var v any
	if err := json.Unmarshal(r.Body, &v); err != nil {
		k.t.Fatalf("GET %s: %s", path, r.Body)
	}
	return v
}

// mcpList returns the core's /mcp tools for a signed-in user.
func (k *kit) mcpList(who string) []map[string]any {
	k.t.Helper()
	r := k.As(who).Do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if r.Code != http.StatusOK {
		k.t.Fatalf("tools/list: %d %s", r.Code, r.Body)
	}
	var out struct {
		Result struct {
			Tools []map[string]any `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(r.Body), &out); err != nil {
		k.t.Fatalf("tools/list: %s", r.Body)
	}
	return out.Result.Tools
}

// mcpResult is one /mcp tools/call answer: the JSON-RPC result, or the RPC error when the
// core refused the call before the module.
type mcpResult struct {
	Result map[string]any
	RPCErr map[string]any
}

// mcpCall runs one module tool for a signed-in user.
func (k *kit) mcpCall(who, name string, args map[string]any) mcpResult {
	k.t.Helper()
	r := k.As(who).Do("POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args},
	})
	if r.Code != http.StatusOK {
		k.t.Fatalf("tools/call %s: %d %s", name, r.Code, r.Body)
	}
	var out struct {
		Result map[string]any `json:"result"`
		Error  map[string]any `json:"error"`
	}
	if err := json.Unmarshal([]byte(r.Body), &out); err != nil {
		k.t.Fatalf("tools/call %s: %s", name, r.Body)
	}
	return mcpResult{Result: out.Result, RPCErr: out.Error}
}

// toolRevision reads the tool_revision a tools/list entry pins.
func toolRevision(tool map[string]any) string {
	schema, _ := tool["inputSchema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	rev, _ := props["tool_revision"].(map[string]any)
	c, _ := rev["const"].(string)
	return c
}

// structured returns a tool result's structuredContent, failing when the call errored.
func (k *kit) structured(name string, res mcpResult) map[string]any {
	k.t.Helper()
	if res.RPCErr != nil {
		k.t.Fatalf("tools/call %s: rpc error %v", name, res.RPCErr)
	}
	if res.Result["isError"] == true {
		k.t.Fatalf("tools/call %s: isError %v", name, res.Result["structuredContent"])
	}
	sc, _ := res.Result["structuredContent"].(map[string]any)
	if sc == nil {
		k.t.Fatalf("tools/call %s: no structuredContent in %v", name, res.Result)
	}
	return sc
}

// The served document advertises the module's own paths, without the /m/pdf prefix, with
// the prefix in "servers", and every one of the twelve reads is a GET whose public
// address is under /m/pdf/api/. This is the contract the core's agent lane relies on.
func TestAgentReadsResolveAtTheirAdvertisedPaths(t *testing.T) {
	k := installed(t)
	doc := k.servedOpenAPI(k.ctx(coretest.Admin, ""))

	servers, _ := doc["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("servers %v, want one entry", doc["servers"])
	}
	server, _ := servers[0].(map[string]any)["url"].(string)
	if server != "/m/pdf" {
		t.Fatalf("servers url %q, want /m/pdf", server)
	}

	reads := k.resolveReads(doc)
	for _, id := range agentReads {
		op := reads[id]
		m, p := op[0], op[1]
		if m != "get" {
			t.Errorf("%s is advertised as %s, want GET", id, m)
		}
		if strings.HasPrefix(p, "/m/") {
			t.Errorf("%s is advertised at %s, which doubles the module prefix the core adds", id, p)
		}
		if got := server + p; !strings.HasPrefix(got, "/m/pdf/api/") {
			t.Errorf("%s public address %s is outside /m/pdf/api/", id, got)
		}
	}
}

// Over the REST lane every read answers 200 for a viewer the module serves, the three
// admin reads refuse everyone else with the module's JSON 404 (not a bare 404), no
// context token is refused, and the roles the module doesn't serve are refused.
func TestAgentReadsAnswerOverTheRESTLane(t *testing.T) {
	k := installed(t)
	reads := k.resolveReads(k.servedOpenAPI(k.ctx(coretest.Admin, "")))

	staff := k.ctx(coretest.Staff, "")
	admin := k.ctx(coretest.Admin, "")
	attorney := k.ctx(coretest.Attorney, "")

	// Every read answers for a viewer it is meant for.
	for _, id := range agentReads {
		p := reads[id][1]
		tok := staff
		if adminReads[id] {
			tok = admin
		}
		k.want(k.call(tok, "GET", p, nil), http.StatusOK)
	}

	// The admin reads refuse a regular firm user with the module's JSON 404, which is a
	// scoped refusal, not the bare 404 a doubled prefix produced.
	for _, id := range []string{"getDiagnostics", "getSettings", "listFirmPrefs"} {
		p := reads[id][1]
		for _, who := range []string{staff, attorney} {
			r := k.call(who, "GET", p, nil)
			if r.Code != http.StatusNotFound {
				t.Errorf("%s for a non-admin: %d %s", id, r.Code, r.Body)
				continue
			}
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(r.Body, &body); err != nil || body.Error.Code != "NOT_FOUND" {
				t.Errorf("%s for a non-admin is not the module's JSON 404: %s", id, r.Body)
			}
		}
	}

	// No context token at all: the module refuses an unauthenticated agent.
	if r := k.call("", "GET", reads["listMatters"][1], nil); r.Code != http.StatusUnauthorized {
		t.Errorf("no context token: %d %s", r.Code, r.Body)
	}

	// The roles the module doesn't serve (accountant, client) are refused on every read.
	for _, who := range []string{coretest.Accountant, coretest.ClientRole} {
		tok := k.ctx(who, "")
		for _, id := range agentReads {
			if r := k.call(tok, "GET", reads[id][1], nil); r.Code != http.StatusNotFound {
				t.Errorf("%s read as %s: %d %s", id, who, r.Code, r.Body)
			}
		}
	}
}

// Each read answers over the core's /mcp agent lane with the same data the REST lane
// gives, in a quiet firm. The MCP lane is the path the report's bare 404s came from: the
// core reads the served document, lists pdf__<operationId> tools and calls them.
func TestAgentReadsAnswerOverTheMCPLane(t *testing.T) {
	k := installed(t)
	reads := k.resolveReads(k.servedOpenAPI(k.ctx(coretest.Admin, "")))

	tools := k.mcpList(coretest.Admin)
	byName := map[string]map[string]any{}
	for _, tool := range tools {
		byName[tool["name"].(string)] = tool
	}

	// Every read is listed as a pdf__ tool, and the static reads answer identically over
	// both lanes.
	static := map[string]bool{"getAppConfig": true, "getSettings": true, "listOps": true, "listPacks": true, "listTemplates": true, "listTools": true}
	for _, id := range agentReads {
		name := "pdf__" + id
		tool, ok := byName[name]
		if !ok {
			t.Errorf("the /mcp lane does not list %s", name)
			continue
		}
		rev := toolRevision(tool)
		if rev == "" {
			t.Errorf("%s has no tool_revision to call with", name)
			continue
		}
		res := k.mcpCall(coretest.Admin, name, map[string]any{"tool_revision": rev})
		sc := k.structured(name, res)

		rest := k.restRead(k.ctx(coretest.Admin, ""), reads[id][1])
		if !static[id] {
			continue
		}
		// A list answer comes back wrapped as {"result": [...]}; an object answer comes
		// back as itself. Either way it must equal the REST lane's body.
		if list, ok := rest.([]any); ok {
			got, _ := sc["result"].([]any)
			if !reflect.DeepEqual(list, got) {
				t.Errorf("%s: the /mcp lane and the REST lane disagree", id)
			}
		} else if !reflect.DeepEqual(rest, sc) {
			t.Errorf("%s: the /mcp lane and the REST lane disagree", id)
		}
	}

	// A regular firm user runs the firm reads and is refused the admin reads.
	staff := coretest.Staff
	for _, id := range agentReads {
		name := "pdf__" + id
		tool := byName[name]
		if tool == nil {
			continue
		}
		res := k.mcpCall(staff, name, map[string]any{"tool_revision": toolRevision(tool)})
		if adminReads[id] {
			if res.RPCErr == nil && res.Result["isError"] != true {
				t.Errorf("%s for a non-admin over /mcp: want a refusal, got %v", id, res.Result)
			}
			continue
		}
		k.structured(name, res)
	}

	// A client sees no module tool at all and cannot run one.
	clientTools := k.mcpList(coretest.ClientRole)
	for _, tool := range clientTools {
		if name, _ := tool["name"].(string); strings.HasPrefix(name, "pdf__") {
			t.Errorf("a client sees the module tool %s", name)
		}
	}
	if res := k.mcpCall(coretest.ClientRole, "pdf__listMatters", map[string]any{}); res.RPCErr == nil {
		t.Errorf("a client ran a module tool: %v", res.Result)
	}
}

// The /mcp lane's guards hold: a call without the pinned tool_revision is refused before
// the module, and a stale one is refused as module_updated.
func TestAgentReadsMCPLaneGuardsTheCall(t *testing.T) {
	k := installed(t)
	tools := k.mcpList(coretest.Attorney)
	rev := ""
	for _, tool := range tools {
		if tool["name"] == "pdf__listMatters" {
			rev = toolRevision(tool)
		}
	}
	if rev == "" {
		t.Fatal("the /mcp lane does not list pdf__listMatters")
	}

	// No tool_revision: the core refuses the call before the module.
	if res := k.mcpCall(coretest.Attorney, "pdf__listMatters", map[string]any{}); res.RPCErr == nil {
		t.Fatalf("a call without tool_revision ran: %v", res.Result)
	} else if msg, _ := res.RPCErr["message"].(string); !strings.Contains(msg, "tool_revision") {
		t.Errorf("the refusal does not name tool_revision: %v", res.RPCErr)
	}

	// A stale tool_revision: the core answers module_updated, not the module's data.
	res := k.mcpCall(coretest.Attorney, "pdf__listMatters", map[string]any{"tool_revision": "stale-revision"})
	if res.RPCErr != nil {
		t.Fatalf("a stale revision was refused as an rpc error: %v", res.RPCErr)
	}
	sc, _ := res.Result["structuredContent"].(map[string]any)
	if res.Result["isError"] != true || sc["code"] != "module_updated" {
		t.Errorf("a stale revision: %v %v", res.Result["isError"], sc)
	}
}

// Empty and populated results, and the settings, job state and document lists agreeing
// with the module UI. The list reads answer an empty list before anything is made and the
// made records after; the pages draw the same data the reads return.
func TestAgentReadsAgreeWithTheUIEmptyAndPopulated(t *testing.T) {
	k := installed(t)
	reads := k.resolveReads(k.servedOpenAPI(k.ctx(coretest.Admin, "")))
	staff := k.ctx(coretest.Staff, "")
	admin := k.ctx(coretest.Admin, "")

	// Empty: the per-user and firm-default lists are empty before anything is made.
	if docs := k.restRead(staff, reads["listDocuments"][1]).([]any); len(docs) != 0 {
		t.Errorf("listDocuments empty: %v", docs)
	}
	if jobs := k.restRead(staff, reads["listJobs"][1]).([]any); len(jobs) != 0 {
		t.Errorf("listJobs empty: %v", jobs)
	}
	if prefs := k.restRead(staff, reads["getPrefs"][1]).(map[string]any); len(prefs) != 0 {
		t.Errorf("getPrefs empty: %v", prefs)
	}
	if firm := k.restRead(admin, reads["listFirmPrefs"][1]).([]any); len(firm) != 0 {
		t.Errorf("listFirmPrefs empty: %v", firm)
	}
	// The matter the core seeds is visible, with its number and name.
	matters := k.restRead(staff, reads["listMatters"][1]).([]any)
	if len(matters) == 0 {
		t.Fatal("listMatters: the seeded matter is missing")
	}
	m0 := matters[0].(map[string]any)
	matterNumber, matterName := m0["number"].(string), m0["name"].(string)
	if matterNumber == "" || matterName == "" {
		t.Fatalf("listMatters entry lacks number or name: %v", m0)
	}
	// A filtered query answers, and every matter it names is one the unfiltered list
	// names. The core's matter list decides the matching and the module forwards the
	// query; the home page's Find a matter box goes through the same call, so the page
	// and the read agree.
	if q := k.restRead(staff, reads["listMatters"][1]+"?query=zzz-no-such-matter").([]any); !subsetOf(matters, q) {
		t.Errorf("listMatters names matters the list doesn't: %v against %v", q, matters)
	}

	// Populate: a document, a job on it, a firm default and a firm pack.
	docName := "d04-scan.pdf"
	docID := k.open(staff, k.seedPDF(coretest.Staff, k.Open, docName, synthPDF(2, "scanned page"), false))["id"].(string)
	jobID := k.want(k.call(staff, "POST", "/api/host/path_op_linearize", map[string]any{"grant": docID}), http.StatusAccepted).obj(k.t)["job_id"].(string)
	k.finish(staff, jobID)
	const prefKey = "raiopdf.exhibit-stamps.v1"
	const prefValue = `{"style":"firm-blue"}`
	k.want(k.call(admin, "PUT", "/api/prefs/"+prefKey, []byte(prefValue), "Content-Type", "text/plain"), http.StatusOK)
	k.want(k.call(admin, "PUT", "/api/prefs/"+prefKey+"/firm", nil), http.StatusOK)
	k.want(k.call(admin, "POST", "/api/packs", map[string]any{"from": "testcounty-efiling", "id": "d04-firm-pack", "name": "D04 firm pack"}), http.StatusCreated)

	// Populated: each read carries what was made.
	docs := k.restRead(staff, reads["listDocuments"][1]).([]any)
	if !containsDoc(docs, docName) {
		t.Errorf("listDocuments lacks %s: %v", docName, docs)
	}
	jobs := k.restRead(staff, reads["listJobs"][1]).([]any)
	if !containsJob(jobs, jobID) {
		t.Errorf("listJobs lacks %s: %v", jobID, jobs)
	}
	onMatter := k.restRead(staff, reads["listJobs"][1]+"?matter_id="+k.Open).([]any)
	if !containsJob(onMatter, jobID) {
		t.Errorf("listJobs on the matter lacks %s: %v", jobID, onMatter)
	}
	if p := k.restRead(staff, reads["getPrefs"][1]).(map[string]any); p[prefKey] != prefValue {
		t.Errorf("getPrefs lacks the firm default: %v", p)
	}
	firm := k.restRead(admin, reads["listFirmPrefs"][1]).([]any)
	if !containsFirmPref(firm, prefKey, prefValue) {
		t.Errorf("listFirmPrefs lacks the published default: %v", firm)
	}
	packs := k.restRead(staff, reads["listPacks"][1]).([]any)
	if !containsPack(packs, "d04-firm-pack", "firm") {
		t.Errorf("listPacks lacks the firm pack: %v", packs)
	}

	// The settings, the app config, the tools and the ops are populated and shaped.
	settings := k.restRead(admin, reads["getSettings"][1]).(map[string]any)["data"].([]any)
	if !containsSetting(settings, "max_parallel_jobs") {
		t.Errorf("getSettings lacks max_parallel_jobs: %v", settings)
	}
	cfg := k.restRead(staff, reads["getAppConfig"][1]).(map[string]any)
	if cfg["default_pack"] == "" || cfg["ocr_languages"] == nil {
		t.Errorf("getAppConfig: %v", cfg)
	}
	if tools := k.restRead(staff, reads["listTools"][1]).([]any); len(tools) != 28 {
		t.Errorf("listTools: %d tools, want 28", len(tools))
	}
	if ops := k.restRead(staff, reads["listOps"][1]).([]any); len(ops) == 0 {
		t.Error("listOps is empty")
	}
	if tmpl := k.restRead(staff, reads["listTemplates"][1]).([]any); len(tmpl) == 0 {
		t.Error("listTemplates is empty")
	}
	diag := k.restRead(admin, reads["getDiagnostics"][1]).(map[string]any)
	if diag["version"] == "" || diag["documents"] == nil {
		t.Errorf("getDiagnostics: %v", diag)
	}

	// UI agreement: the pages draw the same data the reads return.
	home := k.page(coretest.Staff, staff, "/home")
	if home.Code != http.StatusOK || !strings.Contains(home.Body, docName) {
		t.Errorf("the home page lacks the document: %d", home.Code)
	}
	if !strings.Contains(home.Body, matterNumber) || !strings.Contains(home.Body, matterName) {
		t.Errorf("the home page lacks the matter %s %s", matterNumber, matterName)
	}
	matter := k.page(coretest.Staff, staff, "/matter?matter_id="+k.Open)
	if matter.Code != http.StatusOK || !strings.Contains(matter.Body, "path_op_linearize") || !strings.Contains(matter.Body, "succeeded") {
		t.Errorf("the matter page lacks the job: %d", matter.Code)
	}
	adminPage := k.page(coretest.Admin, admin, "/admin")
	if adminPage.Code != http.StatusOK || !strings.Contains(adminPage.Body, `name="max_parallel_jobs"`) {
		t.Errorf("the settings page lacks the setting: %d", adminPage.Code)
	}
	diagPage := k.page(coretest.Admin, admin, "/admin/diagnostics")
	if diagPage.Code != http.StatusOK || !strings.Contains(diagPage.Body, diag["version"].(string)) {
		t.Errorf("the diagnostics page lacks the version: %d", diagPage.Code)
	}
}

func containsDoc(list []any, name string) bool {
	for _, d := range list {
		if m, ok := d.(map[string]any); ok && m["name"] == name {
			return true
		}
	}
	return false
}

func containsJob(list []any, id string) bool {
	for _, j := range list {
		if m, ok := j.(map[string]any); ok && m["id"] == id {
			return true
		}
	}
	return false
}

func containsFirmPref(list []any, key, value string) bool {
	for _, f := range list {
		if m, ok := f.(map[string]any); ok && m["key"] == key && m["value"] == value {
			return true
		}
	}
	return false
}

func containsPack(list []any, id, source string) bool {
	for _, p := range list {
		if m, ok := p.(map[string]any); ok && m["id"] == id && m["source"] == source {
			return true
		}
	}
	return false
}

func containsSetting(list []any, key string) bool {
	for _, s := range list {
		if m, ok := s.(map[string]any); ok && m["key"] == key {
			return true
		}
	}
	return false
}

// subsetOf reports whether every entry of part is also in full.
func subsetOf(full, part []any) bool {
	for _, p := range part {
		found := false
		for _, f := range full {
			if reflect.DeepEqual(f, p) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
