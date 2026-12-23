// Package pdf is the PDF module for Togavsu: RaioPDF, Macrify LLC's free PDF suite for
// law firms, run inside the module container, with documents coming from and going back
// to Togavsu's matter files. This package holds what ships beside the code: the package
// files (manifest and migrations) and the module pages. The server is internal/server;
// cmd/pdf runs it or packages the module.
//
// RaioPDF is Copyright (c) 2026 Macrify LLC, GPL-3.0-only
// (https://github.com/Macrify-LLC/raiopdf). formbook is by David Awad, GPL-3.0
// (https://github.com/davidawad/formbook). See NOTICE.
package pdf

import (
	"embed"
	"io/fs"
	"strings"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// ID is the module id from the manifest.
const ID = "pdf"

// Version is the module version from the manifest.
const Version = "1.0.1"

// Prefix is where the core serves the module's pages and API.
const Prefix = "/m/" + ID

//go:embed package
var packageFS embed.FS

//go:embed pages
var pagesFS embed.FS

// toolListing is RaioPDF's MCP tools/list answer (every tool with its input and output
// schema), checked against the MCP server itself by
// raio/apps/mcp/test/togavsuToolListing.test.ts.
//
//go:embed raio/apps/mcp/togavsu-tool-listing.json
var toolListing []byte

// ToolListing returns RaioPDF's MCP tool listing: {"tools": [{name, title, description,
// inputSchema, outputSchema, annotations}]}, the schemas as the MCP server advertises
// them (absolute paths). The agent API rewrites the path fields as file references.
func ToolListing() []byte { return append([]byte(nil), toolListing...) }

// Files returns the package directory's own files (manifest, pending.yaml, migrations)
// by package path, read the way the kit reads a package directory.
func Files() (map[string][]byte, error) {
	sub, err := fs.Sub(packageFS, "package")
	if err != nil {
		return nil, err
	}
	return modulekit.Files(sub)
}

// Manifest returns the package's manifest text.
func Manifest() ([]byte, error) {
	return packageFS.ReadFile("package/" + modulekit.ManifestFile)
}

// Pages returns the module pages (templates, stylesheet, script).
func Pages() fs.FS {
	sub, err := fs.Sub(pagesFS, "pages")
	if err != nil {
		panic(err)
	}
	return sub
}

// SettingDefaults returns each setting's default value from the manifest, so the server
// falls back to the shipped default (and nothing else) when the core can't answer.
func SettingDefaults() (map[string]string, error) {
	raw, err := Manifest()
	if err != nil {
		return nil, err
	}
	m, err := modulekit.ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, s := range m.Settings {
		out[s.Key] = strings.TrimSpace(s.Default)
	}
	return out, nil
}
