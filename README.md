# Togavsu PDF

The PDF module for [Togavsu](https://github.com/CharitonMedia/togavsu). It brings RaioPDF, a free PDF suite built for law firms, into Togavsu: view, search, annotate, fill and sign, organize pages, OCR, verified redaction, Bates numbering, production sets, exhibit binders, Prepare for Filing with court rule packs, case captions and table of authorities. Documents open from a matter's files and save back to them. Every feature is also a JSON endpoint for agents.

## Credits

This module is built on the work of others, and we are grateful for it.

- **RaioPDF** by Macrify LLC ([Macrify-LLC/raiopdf](https://github.com/Macrify-LLC/raiopdf)), GPL-3.0. The engine, the legal workflows and the screens are RaioPDF's, imported whole into [`raio/`](raio/) from our fork [CharitonMedia/raiopdf](https://github.com/CharitonMedia/raiopdf). RaioPDF in turn bundles Stirling-PDF (MIT core), Tesseract, OCRmyPDF, qpdf, Ghostscript and PDF.js; see [`raio/licenses/`](raio/licenses/).
- **formbook** by David Awad ([davidawad/formbook](https://github.com/davidawad/formbook)), GPL-3.0. The court templates and rule notes for Missouri and the federal courts in Missouri are formbook's, in [`formbook/`](formbook/).

[NOTICE](NOTICE) lists what came from each project, at which commit, and what we changed.

## License

GPL-3.0. See [LICENSE](LICENSE). Because RaioPDF and formbook are GPL-3.0, this module is too. The source for every image we publish is this repository at the release tag.

## Build

[docs/PRD.md](docs/PRD.md) is the approved scope and design. Build rules for agents are in [AGENTS.md](AGENTS.md).
