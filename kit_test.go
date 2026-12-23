package pdf

import (
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// files is the package directory as the kit reads it, checked equal to the embedded
// package the binary ships.
func files(t *testing.T) map[string][]byte {
	t.Helper()
	f, err := modulekit.ReadDir("package")
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := Files()
	if err != nil {
		t.Fatal(err)
	}
	if len(f) != len(embedded) {
		t.Fatalf("the package directory has %d files and the embedded package %d", len(f), len(embedded))
	}
	for k, v := range f {
		if string(embedded[k]) != string(v) {
			t.Fatalf("embedded %s differs from the package directory", k)
		}
	}
	return f
}

func TestPackageInstallsOnPinnedCore(t *testing.T) {
	f := files(t)
	ip, err := modulekit.Installable(f)
	if err != nil {
		t.Fatalf("package/pending.yaml doesn't cover every refusal of the pinned core: %v", err)
	}
	if refs := ip.UnusedRefusals(); len(refs) != 0 {
		t.Fatalf("pending entries that hold nothing back: %v", refs)
	}
	if refs := modulekit.CheckAll(ip.Files); len(refs) != 0 {
		t.Fatalf("the installable package is refused: %v", refs)
	}
	pkg, ms, err := modulekit.Check(ip.Files)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Manifest.ID != ID || pkg.Manifest.Version != Version || len(ms) != 2 {
		t.Fatalf("checked %s %s with %d migrations", pkg.Manifest.ID, pkg.Manifest.Version, len(ms))
	}
	if pkg.Manifest.Container.DataDir != "/var/lib/togavsu-pdf" || pkg.Manifest.Container.Quiesce != "/quiesce" {
		t.Fatalf("container: %+v", pkg.Manifest.Container)
	}
	if n := modulekit.Network(pkg.Manifest); len(n) != 0 {
		t.Fatalf("the module declares network access: %v", n)
	}
}

func TestBuildSignVerify(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signed, _, err := modulekit.BuildInstallable(priv, files(t))
	if err != nil {
		t.Fatal(err)
	}
	v, _, err := modulekit.VerifyFile(signed, []modulekit.TrustedKey{modulekit.Trust(pub)})
	if err != nil || v.ModuleID != ID {
		t.Fatalf("verify: %s %v", v.ModuleID, err)
	}
	other, _, _ := ed25519.GenerateKey(nil)
	if _, _, err := modulekit.VerifyFile(signed, []modulekit.TrustedKey{modulekit.Trust(other)}); modulekit.Code(err) != modulekit.CodeUnsigned {
		t.Fatalf("an untrusted signer was accepted: %q %v", modulekit.Code(err), err)
	}
}

func TestSettingsSourceCheck(t *testing.T) {
	if err := modulekit.CheckSource("."); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src := "package m\n\nimport \"os\"\n\nfunc f() string { return os.Getenv(\"X\") }\n"
	if err := os.WriteFile(filepath.Join(dir, "m.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if modulekit.CheckSource(dir) == nil {
		t.Fatal("the check passed an environment read")
	}
}

func TestSettingDefaultsComeFromTheManifest(t *testing.T) {
	d, err := SettingDefaults()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"default_pack": "missouri-efiling", "ocr_languages": "eng", "production_attorney_only": "true",
		"engine_max_heap_mb": "2048", "engine_idle_minutes": "15", "max_parallel_jobs": "2", "node_lane_max_mb": "400",
		"max_input_mb": "500", "work_retention_hours": "24", "large_doc_threshold_mb": "50"}
	if len(d) != len(want) {
		t.Fatalf("settings: %v", d)
	}
	for k, v := range want {
		if d[k] != v {
			t.Errorf("%s = %q, want %q (PRD section 8)", k, d[k], v)
		}
	}
}

func TestCreditsInManifestAndHelp(t *testing.T) {
	m := string(files(t)[modulekit.ManifestFile])
	for _, want := range []string{"RaioPDF", "Macrify LLC", "https://github.com/Macrify-LLC/raiopdf", "https://github.com/CharitonMedia/raiopdf",
		"formbook", "David Awad", "https://github.com/davidawad/formbook", "title: About and credits", "https://github.com/CharitonMedia/togavsu-pdf"} {
		if !strings.Contains(m, want) {
			t.Errorf("the manifest doesn't name %q", want)
		}
	}
	pkg, err := modulekit.ParseManifest([]byte(m))
	if err != nil {
		t.Fatal(err)
	}
	wantPages := []string{"overview", "opening-saving", "filing", "redaction", "bates-productions", "exhibits-binders", "court-templates", "agents", "about"}
	if len(pkg.Help.Pages) != len(wantPages) {
		t.Fatalf("help pages: %+v", pkg.Help)
	}
	for i, p := range pkg.Help.Pages {
		if p.ID != wantPages[i] {
			t.Errorf("help page %d is %s, want %s", i, p.ID, wantPages[i])
		}
		if strings.Contains(p.Body, "\u2014") || strings.Contains(p.Title, "\u2014") {
			t.Errorf("help page %s has an em dash", p.ID)
		}
	}

	t.Run("MOD-PDF-17", func(t *testing.T) {
		for _, name := range []string{"README.md", "NOTICE"} {
			data, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			checkCredits(t, name, string(data))
		}
		checkCredits(t, "About and credits help page", pkg.Help.Pages[len(wantPages)-1].Body)
	})
}

func checkCredits(t *testing.T, surface, content string) {
	t.Helper()
	for _, credit := range []string{
		"RaioPDF", "Macrify LLC", "https://github.com/Macrify-LLC/raiopdf",
		"https://github.com/CharitonMedia/raiopdf", "formbook", "David Awad",
		"https://github.com/davidawad/formbook",
	} {
		if !strings.Contains(content, credit) {
			t.Errorf("%s is missing %q", surface, credit)
		}
	}
}

func TestReleaseVersionsAgree(t *testing.T) {
	pkg, err := modulekit.ParseManifest(files(t)[modulekit.ManifestFile])
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Version != Version {
		t.Errorf("manifest version = %q, want %q", pkg.Version, Version)
	}
	var spec struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	data, err := os.ReadFile("docs/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Info.Version != Version {
		t.Errorf("OpenAPI version = %q, want %q", spec.Info.Version, Version)
	}
}
