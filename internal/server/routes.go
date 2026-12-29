package server

import (
	"net/http"
	"reflect"
	"regexp"
	"strings"
)

// route is one page or JSON endpoint. Every JSON endpoint is listed in the module's
// OpenAPI document at /api/openapi.json with its operationId, so an agent reaches what a
// person reaches.
type route struct {
	Method string
	Path   string
	Op     string   // operationId: unique and stable
	Query  []string // query parameters the endpoint reads
	Body   any      // the JSON body's Go type, when it takes one
	// BodyDesc describes a free-form JSON body.
	BodyDesc string
	Raw      string // the media type of a raw body
	Result   string // a non-JSON answer's media type
	Summary  string
	Admin    bool
	Page     bool
	// OwnHold: the handler holds its own writes against a backup (job endpoints, which
	// may wait for a job that needs its own hold).
	OwnHold bool
	// Job: the endpoint may answer 202 {"job_id"} (unless called with ?wait=true).
	Job bool
	// TokenInPath: the path's token is the credential, not the context header (a print
	// link a new browser tab opens).
	TokenInPath bool
	h           func(http.ResponseWriter, *http.Request, viewer)
	handler     http.HandlerFunc
}

type anyObject map[string]any

func (s *Server) routes() []route {
	rs := []route{
		{Method: "GET", Path: "/home", Summary: "PDF home: recent documents and Open a matter file", Page: true, h: s.homePage},
		{Method: "GET", Path: "/matter", Summary: "Matter PDF tab", Page: true, h: s.matterPage},
		{Method: "GET", Path: "/matter/tools", Summary: "Open PDF tools on a matter", Page: true, h: s.matterPage},
		{Method: "GET", Path: "/admin", Summary: "PDF settings", Page: true, Admin: true, h: s.adminSettingsPage},
		{Method: "GET", Path: "/admin/packs", Summary: "Court packs", Page: true, Admin: true, h: s.adminPacksPage},
		{Method: "GET", Path: "/admin/packs/{id}", Summary: "One court pack and its firm values", Page: true, Admin: true, h: s.adminPackPage},
		{Method: "GET", Path: "/admin/firm-defaults", Summary: "Firm default stamp designs and case profiles", Page: true, Admin: true, h: s.adminFirmDefaultsPage},
		{Method: "GET", Path: "/admin/diagnostics", Summary: "Scrubbed diagnostics", Page: true, Admin: true, h: s.adminDiagnosticsPage},

		{Method: "GET", Path: "/api/matters", Op: "listMatters", Query: []string{"query"}, Summary: "Matters the viewer can see (query filters by number or name)", h: s.listMatters},
		{Method: "GET", Path: "/api/matters/{matter_id}/files", Op: "listMatterFiles", Query: []string{"type"}, Summary: "Files on a matter (type=pdf keeps the PDFs)", h: s.listMatterFiles},

		{Method: "POST", Path: "/api/documents", Op: "openDocument", Body: openInput{}, Summary: "Open a matter file version as a working copy (file_id, version_id optional)", h: s.openDocument},
		{Method: "GET", Path: "/api/documents", Op: "listDocuments", Summary: "The viewer's open documents, last used first", h: s.listDocuments},
		{Method: "GET", Path: "/api/documents/{id}", Op: "getDocument", Query: []string{"recover"}, Summary: "One open document", h: s.getDocument},
		{Method: "GET", Path: "/api/documents/{id}/content", Op: "readDocumentContent", Result: "application/pdf", Summary: "The working copy's bytes; send Range for a byte range", h: s.readDocumentContent},
		{Method: "POST", Path: "/api/documents/{id}/save", Op: "saveDocument", Raw: "application/pdf", Query: []string{"replace_version"}, Summary: "Save as a new version of the source file (body: new PDF bytes, or empty to save the working copy). Answers 409 NEWER_VERSION, saving nothing, when the file has a newer version than the one opened; send that version's id as replace_version to save on top of it", h: s.saveDocument},
		{Method: "POST", Path: "/api/documents/{id}/save-as", Op: "saveDocumentAs", Raw: "application/pdf", Query: []string{"matter_id", "name"}, Summary: "Publish as a new file on a matter (body: new PDF bytes, or empty for the working copy)", h: s.saveDocumentAs},
		{Method: "DELETE", Path: "/api/documents/{id}", Op: "closeDocument", Summary: "Close a document and remove its working copy", h: s.closeDocument},
		{Method: "PUT", Path: "/api/documents/{id}/working", Op: "putWorkingCopy", Raw: "application/pdf", Query: []string{"drop_draft", "recovery_from"}, Summary: "Keep new PDF bytes in the working copy without saving a version (autosave); drop_draft=1 removes the draft with them", h: s.putWorking},
		{Method: "PUT", Path: "/api/documents/{id}/recovery-claim", Op: "claimDocumentRecovery", Query: []string{"tab_id", "take_over"}, Summary: "Claim a document for recovery in one browser tab", h: s.claimRecovery},
		{Method: "DELETE", Path: "/api/documents/{id}/recovery-claim", Op: "releaseDocumentRecovery", Query: []string{"tab_id"}, Summary: "Release a browser tab's recovery claim", h: s.claimRecovery},
		{Method: "GET", Path: "/api/documents/{id}/draft", Op: "getDraft", Summary: "The document's autosaved unsaved edits (draft is null when there are none)", h: s.getDraft},
		{Method: "PUT", Path: "/api/documents/{id}/draft", Op: "putDraft", Body: anyObject{}, Summary: "Autosave the app's unsaved edits for a document (any JSON)", h: s.putDraft},
		{Method: "DELETE", Path: "/api/documents/{id}/draft", Op: "deleteDraft", Summary: "Remove a document's autosaved edits", h: s.deleteDraft},
		{Method: "POST", Path: "/api/documents/{id}/print", Op: "printDocument", Summary: "A one-time link that opens the working copy in a new tab to print", h: s.printDocument},
		{Method: "POST", Path: "/api/print", Op: "printBytes", Raw: "application/pdf", Query: []string{"name"}, Summary: "A one-time link that opens the body's PDF in a new tab to print", h: s.printBytes},

		{Method: "POST", Path: "/api/uploads", Op: "startUpload", Body: startUploadInput{}, Summary: "Start a chunked upload of a local PDF (name, size)", h: s.startUpload},
		{Method: "PUT", Path: "/api/uploads/{upload_id}", Op: "putUploadChunk", Raw: "application/octet-stream", Query: []string{"offset"}, Summary: "Send one chunk at the bytes received so far (X-Upload-Offset or offset)", h: s.putUploadChunk},
		{Method: "POST", Path: "/api/uploads/{upload_id}/finish", Op: "finishUpload", Summary: "Finish an upload: an unsaved document with no source file", h: s.finishUpload},
		{Method: "DELETE", Path: "/api/uploads/{upload_id}", Op: "abortUpload", Summary: "Abort an upload", h: s.abortUpload},

		{Method: "POST", Path: "/api/host/{command}", Op: "runHostCommand", Body: anyObject{}, Query: []string{"wait"}, OwnHold: true, Job: true, Summary: "Run a RaioPDF command with document ids for files (long ones answer 202 with a job id)", h: s.runHostCommand},

		{Method: "GET", Path: "/api/tools", Op: "listTools", Summary: "RaioPDF's tools for agents, each with its input schema (file fields take document or file ids)", h: s.listTools},
		{Method: "GET", Path: "/api/tools/{tool}", Op: "getTool", Summary: "One tool with its input and output schema", h: s.getTool},
		{Method: "POST", Path: "/api/tools/{tool}", Op: "runTool", Body: anyObject{}, BodyDesc: "The tool's input fields (GET /m/pdf/api/tools/{tool}): file fields take document or file ids, and matter_id (with an optional output_name) says where outputs are published.", Query: []string{"wait"}, OwnHold: true, Job: true, Summary: "Run a RaioPDF tool; outputs are published on matter_id and come back as core file ids", h: s.runTool},
		{Method: "GET", Path: "/api/ops", Op: "listOps", Summary: "The engine's operations for agents, each with its input schema", h: s.listOps},
		{Method: "POST", Path: "/api/ops/{op}", Op: "runOp", Body: anyObject{}, BodyDesc: "The op's arguments (GET /m/pdf/api/ops): file arguments take document or file ids, and matter_id publishes outputs on a matter.", Query: []string{"wait"}, OwnHold: true, Job: true, Summary: "Run an engine operation; short ones answer at once, the rest answer 202 with a job id", h: s.runOp},

		{Method: "GET", Path: "/api/jobs", Op: "listJobs", Query: []string{"matter_id"}, Summary: "The viewer's recent jobs, newest first", h: s.listJobs},
		{Method: "GET", Path: "/api/jobs/{id}", Op: "getJob", Summary: "A job's status, progress and result", h: s.getJob},
		{Method: "GET", Path: "/api/jobs/{id}/events", Op: "streamJobEvents", Result: "application/x-ndjson", Summary: "A job's progress as NDJSON, then its result or error", h: s.streamJobEvents},
		{Method: "POST", Path: "/api/jobs/{id}/cancel", Op: "cancelJob", Summary: "Cancel a job", h: s.cancelJob},

		{Method: "GET", Path: "/api/prefs", Op: "getPrefs", Summary: "The viewer's preferences, with firm defaults for keys they haven't set", h: s.getPrefs},
		{Method: "GET", Path: "/api/prefs/firm", Op: "listFirmPrefs", Summary: "Firm default preferences", Admin: true, h: s.listFirmPrefs},
		{Method: "PUT", Path: "/api/prefs/{key}", Op: "putPref", Raw: "text/plain", Summary: "Set one of the viewer's preferences (body: the value as text)", h: s.putPref},
		{Method: "DELETE", Path: "/api/prefs/{key}", Op: "deletePref", Summary: "Clear one of the viewer's preferences", h: s.deletePref},
		{Method: "PUT", Path: "/api/prefs/{key}/firm", Op: "publishFirmPref", Summary: "Publish the admin's own value as the firm default (stamps, case profiles, binder preset, filing preferences)", Admin: true, h: s.publishFirmPref},
		{Method: "DELETE", Path: "/api/prefs/{key}/firm", Op: "deleteFirmPref", Summary: "Remove a firm default", Admin: true, h: s.deleteFirmPref},

		{Method: "GET", Path: "/api/packs", Op: "listPacks", Summary: "Court packs, bundled and firm", h: s.listPacks},
		{Method: "POST", Path: "/api/packs", Op: "createFirmPack", Body: firmPackInput{}, Summary: "Copy a pack into a firm pack (from, id, name)", Admin: true, h: s.createFirmPack},
		{Method: "GET", Path: "/api/packs/{id}", Op: "getPack", Summary: "A pack as shipped, with the firm's values for it", h: s.getPack},
		{Method: "DELETE", Path: "/api/packs/{id}", Op: "deleteFirmPack", Summary: "Remove a firm pack", Admin: true, h: s.deleteFirmPack},
		{Method: "PUT", Path: "/api/packs/{id}/values", Op: "setPackValues", Body: []packValueInput{}, Summary: "Set firm values in a pack: [{pointer, value}]", Admin: true, h: s.setPackValues},
		{Method: "DELETE", Path: "/api/packs/{id}/values", Op: "resetPackValue", Query: []string{"pointer"}, Summary: "Reset one firm value to the pack's own", Admin: true, h: s.resetPackValue},

		{Method: "GET", Path: "/api/templates", Op: "listTemplates", Summary: "formbook courts and document types", h: s.listTemplates},
		{Method: "POST", Path: "/api/templates/render", Op: "renderTemplate", Body: renderInput{}, Summary: "Render a caption or cover page as an unsaved document", h: s.renderTemplate},

		{Method: "GET", Path: "/api/config", Op: "getAppConfig", Summary: "The module settings the app reads (default pack, OCR languages, size limits)", h: s.getAppConfig},
		{Method: "GET", Path: "/api/settings", Op: "getSettings", Summary: "The module's settings", Admin: true, h: s.getSettings},
		{Method: "PUT", Path: "/api/settings", Op: "saveSettings", Body: anyObject{}, Summary: "Save module settings ({key: value})", Admin: true, h: s.saveSettings},
		{Method: "GET", Path: "/api/diagnostics", Op: "getDiagnostics", Summary: "Scrubbed diagnostics: engine, tools, jobs, work folder", Admin: true, h: s.getDiagnostics},
	}
	for i := range rs {
		rs[i].handler = s.guard(rs[i].Admin, rs[i].h)
	}
	rs = append(rs,
		route{Method: "", Path: "/api/engine/{rest...}", Summary: "The engine proxy", handler: s.guard(false, s.engineProxy)},
		route{Method: "GET", Path: "/app/{path...}", Summary: "The RaioPDF app", handler: s.appAsset},
		// A new browser tab opens this link and can't send the context header: the
		// one-time token is the credential (autosave.go, Print).
		route{Method: "GET", Path: "/api/print/{token}", Op: "openPrintLink", Result: "application/pdf", TokenInPath: true,
			Summary: "A print link's PDF, once (the url printDocument or printBytes answers; the token is the credential)", handler: s.servePrint},
		route{Method: "GET", Path: "/api/openapi.json", Summary: "This document", handler: s.openapi},
	)
	for i := range rs {
		if rs[i].Method == "" {
			rs[i].Method = "*"
		}
	}
	return rs
}

var pathParam = regexp.MustCompile(`\{([a-z_]+)(\.\.\.)?\}`)

func hasBody(method string) bool {
	return method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch
}

// openapi serves the module's OpenAPI document. The core reads it with no viewer to list
// the module's tools; a viewer the module doesn't serve gets 404, like every endpoint.
func (s *Server) openapi(w http.ResponseWriter, r *http.Request) {
	if contextToken(r) != "" {
		v, err := s.viewer(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !v.firm() {
			s.fail(w, r, notFound())
			return
		}
	}
	writeJSON(w, http.StatusOK, s.openapiDoc())
}

// openapiDoc is the module's OpenAPI document. Paths are the module's own, without the
// /m/pdf prefix, and "servers" carries the prefix: the core serves the module at
// /m/pdf, strips one copy of that prefix before forwarding, and adds the prefix itself
// when it calls a module tool as an agent (the core reads a tool's path as under
// /m/{module}), so a path that already carried the prefix would be doubled and the
// module's router would answer a bare 404. Server plus path is the public address
// (/m/pdf/api/...).
func (s *Server) openapiDoc() map[string]any {
	paths := map[string]map[string]any{}
	for _, rt := range s.routes() {
		if rt.Op == "" {
			continue
		}
		p := rt.Path
		if paths[p] == nil {
			paths[p] = map[string]any{}
		}
		params := []map[string]any{}
		for _, m := range pathParam.FindAllStringSubmatch(rt.Path, -one) {
			sch := map[string]any{"type": "string"}
			switch m[one] {
			case "tool":
				sch["enum"] = toolNames
			case "op":
				sch["enum"] = opNames
			}
			params = append(params, map[string]any{"name": m[one], "in": "path", "required": true, "schema": sch})
		}
		for _, q := range rt.Query {
			sch := map[string]any{"type": "string"}
			if q == "wait" {
				sch = map[string]any{"type": "boolean", "description": "Hold the request until the job ends and answer its result."}
			}
			params = append(params, map[string]any{"name": q, "in": "query", "required": false, "schema": sch})
		}
		ok := map[string]any{"description": "OK"}
		if rt.Result != "" {
			ok["content"] = map[string]any{rt.Result: map[string]any{"schema": map[string]string{"type": "string", "format": "binary"}}}
		} else {
			ok["content"] = map[string]any{"application/json": map[string]any{"schema": map[string]any{}}}
		}
		summary := rt.Summary
		if rt.Admin {
			summary += " (admin)"
		}
		responses := map[string]any{"200": ok, "default": map[string]any{"description": "An error: {\"error\": {\"code\", \"message\"}}"}}
		if rt.Op == "openDocument" || rt.Op == "renderTemplate" || rt.Path == "/api/ops/{op}" {
			responses["201"] = map[string]any{"description": "Created", "content": ok["content"]}
		}
		if rt.Op == "renderTemplate" {
			delete(responses, "200")
		}
		if rt.Job {
			responses["202"] = map[string]any{"description": "Running as a job: {\"job_id\"}. Read GET /m/pdf/api/jobs/{id}, or stream GET /m/pdf/api/jobs/{id}/events.",
				"content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "properties": map[string]any{"job_id": map[string]string{"type": "string"}}}}}}
		}
		op := map[string]any{
			"operationId": rt.Op,
			"summary":     summary,
			"parameters":  params,
			"responses":   responses,
			"security":    []map[string][]string{{"contextToken": {}}},
		}
		switch {
		case rt.Raw != "":
			op["requestBody"] = map[string]any{"required": false, "content": map[string]any{rt.Raw: map[string]any{"schema": map[string]string{"type": "string", "format": "binary"}}}}
		case rt.Body != nil:
			body := map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": schemaOf(reflect.TypeOf(rt.Body))}}}
			if rt.BodyDesc != "" {
				body["description"] = rt.BodyDesc
			}
			op["requestBody"] = body
		case hasBody(rt.Method):
			op["requestBody"] = map[string]any{"required": false, "content": map[string]any{"application/json": map[string]any{"schema": map[string]string{"type": "object"}}}}
		}
		if rt.TokenInPath {
			op["security"] = []map[string][]string{}
		}
		paths[p][strings.ToLower(rt.Method)] = op
	}
	return map[string]any{
		"openapi": "3.0.3",
		"info":    map[string]string{"title": "PDF", "version": versionString()},
		"servers": []map[string]any{{"url": prefix}},
		"paths":   paths,
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"contextToken": map[string]string{"type": "apiKey", "in": "header", "name": "X-Togavsu-Context-Token"},
			},
		},
	}
}

// schemaOf is a JSON schema for a body's Go type: its json fields.
func schemaOf(t reflect.Type) map[string]any {
	switch t.Kind() {
	case reflect.Struct:
		props := map[string]any{}
		for i := range t.NumField() {
			f := t.Field(i)
			name := strings.Split(f.Tag.Get("json"), ",")[zero]
			if name == "" || name == "-" {
				continue
			}
			props[name] = schemaOf(f.Type)
		}
		return map[string]any{"type": "object", "properties": props}
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{}
		}
		return map[string]any{"type": "array", "items": schemaOf(t.Elem())}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": true}
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int64:
		return map[string]any{"type": "integer"}
	default:
		return map[string]any{}
	}
}

// toolNames and opNames are the agent API's tools and ops, for the OpenAPI document's
// path parameters.
var toolNames, opNames = func() ([]string, []string) {
	var tools []string
	if list, _, err := agentTools(); err == nil {
		for _, t := range list {
			tools = append(tools, t.Name)
		}
	}
	ops := make([]string, zero, len(agentOps))
	for _, o := range agentOps {
		ops = append(ops, o.Name)
	}
	return tools, ops
}()
