# Sources: Missouri and federal Missouri packs

Togavsu: these four packs were added for the Togavsu PDF module (CharitonMedia/togavsu-pdf). They are not part of upstream RaioPDF. Every value in them is a firm setting in the module: a firm admin can change it, and preflight then cites the firm setting next to the authority below.

Packs: `missouri-efiling.json`, `federal-moed-cmecf.json`, `federal-mowd-cmecf.json`, `eighth-circuit-cmecf.json`. All are schemaVersion 2, packVersion 1.0.0, and are listed in `packs.manifest.json` by `scripts/generate-pack-manifest.mjs`. Every constraint and policy carries `lastVerified: 2026-12-18`, the date the sources were read for this build.

Starting point: formbook's `rules.md` for these courts (`formbook/courts/eighth-circuit/...`, pinned commit `97de24f`), which cites primary sources for document form (page size, type, margins, briefs). formbook does not cover e-filing system limits (file size, PDF security, PDF/A), so those come from the courts' own e-filing pages below. formbook has no Missouri circuit court folder; the circuit values come from the Missouri eFiling System pages and Supreme Court Rules.

## Sources read on 2026-12-18

| Pack | Source | URL | What it gave |
| --- | --- | --- | --- |
| missouri-efiling | Missouri Courts, Electronic Filing: Document and Attachment Help (page notes changes effective July 1, 2023) | https://www.courts.mo.gov/page.jsp?id=39916 | PDF only; 8.5 x 11 pages, portrait or landscape; no password protection; 7 MB per document; 20 MB per submission; split into files of 5 MB or less; titles up to 160 characters, special characters other than commas, hyphens and ampersands stripped |
| missouri-efiling | Missouri Courts, Frequently Asked Questions about Electronic Filing (E.1, E.4, A.12) | https://www.courts.mo.gov/page.jsp?id=46525 | 7.0 MB (7,000 KB) per document; 21.0 MB per submission; password or encryption refused; signature by original, stamped or graphic signature or "/s/ Name" (citing Rule 103.04) |
| missouri-efiling | Missouri Courts, Frequently Asked Questions about Portable Document Format (PDF), updated 6/10/14 | https://www.courts.mo.gov/file.jsp?id=35894 | 7.0 MB per document; 21.0 MB per submission; "cannot accept PDF/A formatted documents"; no protection, security or encryption; many judges prefer text-searchable documents |
| missouri-efiling | Missouri Court of Appeals, Western District, Quick Guide to Appellate Practice for Attorneys (rev. July 2023) | https://www.courts.mo.gov/file.jsp?id=197173 | Rule 103.04(a) PDF; 103.04(b) self-contained, no hyperlinks other than system-generated; 103.04(c) hyperlinks in a text-searchable PDF; 103.04(d) signatures; text-searchable PDF for appellate filings; appendix as a separate document (Rule 84.04(h)); 8.5 x 11 |
| missouri-efiling | Supreme Court of Missouri, Order dated December 16, 2025, re: Court Operating Rules 2, 4 and 8 and Rules 19.10, 55.025, 55.0275 and 84.015 (effective July 1, 2026) | https://www.courts.mo.gov/page.jsp?id=228654 | Redaction Requirements in Rules 55.025, 19.10 and 84.015; confidential information as defined in COR 4.24(b); redactions shown as redactions; Confidential Redacted Information Filing Sheet; certification of compliance; COR 2.03 |
| missouri-efiling | Supreme Court of Missouri, Instructions for Filing Briefs | https://www.courts.mo.gov/page.jsp?id=134294 | Appendix filed separately; record documents self-contained with no hyperlinks (Rule 103.04) |
| missouri-efiling | Court Operating Rule 27 (Electronic Filing), Clerk Handbook copy | https://www.courts.mo.gov/courts/ClerkHandbooksP2RulesOnly.nsf/E2AA3309EF5C449186256BE20060C329/F5631C362A919A92862578FD0060CDDD | Defines PDF and approved media; sets no file size or format detail |
| missouri-efiling | formbook, Supreme Court of Missouri rules.md (verified by formbook 2026-10-21 against Rules 84.03 and 84.06) | formbook/courts/eighth-circuit/missouri/state/supreme-court/rules.md | Rule 84.03(b)(1) 8.5 x 11 pages; Rule 84.03(c) text-searchable PDF for appellate applications, motions, suggestions, briefs, writ petitions and answers and returns |
| missouri-efiling | The Missouri Bar, "Management Matters: Be redaction ready for July 1" (June 7, 2023). Secondary; used only to find primary rules and to flag the PDF/A conflict | https://news.mobar.org/management-matters-be-redaction-ready-for-july-1/ | Pointed to Rules 103.04(b)-(d), 2.02(c) and the 2023 redaction changes; suggests PDF/A for self-contained documents |
| federal-moed-cmecf | E.D. Mo. CM/ECF Procedures Manual (rev. 12/1/2026) | https://www.moed.uscourts.gov/sites/moed/files/documents/publications/CMECF_ProceduresManual.pdf | I.D: single PDF over 35 MB rejected; 350 MB per docket entry; print to PDF or scan at 300 dpi; remove all metadata. II.F exhibits as separate named attachments. II.H signatures. II.M redaction |
| federal-moed-cmecf | E.D. Mo. Local Rules | https://www.moed.uscourts.gov/sites/moed/files/CMECF_localrule.pdf | L.R. 2.01(A)(1) 8.5 x 11 pages, 12 point, double spaced; 2.01(A)(2) blank 2 x 2 inch areas in the upper left and upper right corners of the first page; 2.10 electronic filing; 2.17 redaction |
| federal-mowd-cmecf | W.D. Mo. CM/ECF Administrative Guide and User Manual (rev. Aug. 27, 2026) | https://www.mow.uscourts.gov/sites/mow/files/AdministrativeGuideandUserManual.pdf | Converted PDFs are text searchable; scan only what can't be produced electronically; s/Name signatures; privacy notice (redaction) |
| federal-mowd-cmecf | W.D. Mo. Local Rules, effective July 9, 2026 | https://www.mow.uscourts.gov/sites/mow/files/DC-Local_Rules-072026.pdf | L.R. 5.1 mandatory electronic filing (formbook's rules.md cites it as 6.1) |
| federal-mowd-cmecf | W.D. Mo. District FAQs | https://www.mow.uscourts.gov/district/faq | No file size or PDF rule |
| eighth-circuit-cmecf | Eighth Circuit Local Rules (June 17, 2024) | https://www.ca8.uscourts.gov/sites/ca8/files/Eighth%20Circuit%20Local%20Rules%206.17.24.pdf | 8th Cir. R. 25A(g) PDF printed from the word-processing file, searchable; 25A(d), (h) appendices and sealed documents on paper; 25A(j) redaction; 28A(h)(1) single-file brief; 28A(h)(2) virus-scan statement; 28A(h)(3) searchable; 28A(g)(5) addendum separate |
| eighth-circuit-cmecf | Eighth Circuit CM/ECF FAQ (updated 11-08-2021) | https://ecf.ca8.uscourts.gov/files/faq.pdf | "s/" signatures; no file size stated |
| eighth-circuit-cmecf | Federal Rules of Appellate Procedure, Rule 32 (Cornell LII copy) | https://www.law.cornell.edu/rules/frap/rule_32 | FRAP 32(a)(4) 8.5 x 11 paper |
| all three federal packs | AO, PDF-Related Functionality for Public Filers in NextGen CM/ECF Release 1.6 (Nov. 2020), appellate, district and bankruptcy | https://pacer.uscourts.gov/sites/default/files/files/AC_DC_BC_0160ECF_PDF_Functionality.pdf | Rejected: JavaScript, scripts that launch programs, audio and video, encrypted or password-protected, internal attachments. Accepted: PDF/A, external hyperlinks. File size set by each court (Court Information page in CM/ECF) |

## How limits were turned into numbers

- Missouri: "7 MB" and "7.0 MB (or 7,000 KB)" are taken as 7,000,000 bytes, the lower reading. The submission limit is 20 MB on the help page and 21.0 MB in the FAQ; the pack uses 20,000,000 bytes. The help page's "5 MB or less" splitting advice is the split size (`recommendedMaxFileBytes` 5,000,000).
- E.D. Mo.: "35 megabytes" is 35,000,000 bytes and "350 megabytes" is 350,000,000 bytes, the lower reading.

## Values left unknown, and what to check

| Pack | Value | Why | What to check |
| --- | --- | --- | --- |
| missouri-efiling | `pdfa` stance | The 2014 PDF FAQ says the eFiling System cannot accept PDF/A; no newer court source was found, and Missouri Bar guidance from 2023 suggests PDF/A for self-contained documents | Ask the Missouri eFiling help desk whether PDF/A files are accepted now |
| missouri-efiling | `activeContent`, `embeddedFiles` stance | Rule 103.04(b) requires self-contained record documents but names neither scripts nor embedded files | Rule 103.04 text on courts.mo.gov; the eFiling help desk |
| missouri-efiling | `metadataScrub`, `flattenForms` stance | No Missouri rule or eFiling page read addresses them | Same |
| missouri-efiling | clerk stamp space | The eFiling System stamps documents itself; no rule reserving space was found. The pack has no clerk-stamp-space check (placeholder rectangle, as in RaioPDF's federal pack) | Circuit local rules |
| missouri-efiling | filename limits | The 160-character limit applies to titles typed in the system, not PDF filenames; no filename rule was found | eFiling help desk |
| missouri-efiling | Rule 55.03 signature block contents | The rule page on courts.mo.gov renders only navigation to the fetch tool, so the rule text was not read | Rule 55.03 on courts.mo.gov |
| federal-moed-cmecf | `flattenForms` stance | Not addressed in the local rules or Procedures Manual | Clerk's office |
| federal-mowd-cmecf | `maxFileBytes` | Not in the Administrative Guide, local rules or FAQ; CM/ECF shows each court's cap on its Court Information page | CM/ECF Court Information page (set it once as a court profile) |
| federal-mowd-cmecf | page size, `metadataScrub`, `flattenForms` | Local rules set no page size; nothing on metadata or form fields | Assigned judge's procedures |
| eighth-circuit-cmecf | `maxFileBytes` | Not in the local rules or CM/ECF FAQ | CM/ECF Court Information page |
| eighth-circuit-cmecf | `metadataScrub`, `flattenForms` | Not addressed | Clerk's office |

## Access notes

- The Missouri Supreme Court Rule pages on courts.mo.gov (for example Rule 103.04, https://www.courts.mo.gov/page.jsp?id=200011) returned only site navigation to the fetch tool on 2026-12-18; the rule bodies were not in the text. Rule 103.04 subdivisions are cited from the Western District Quick Guide and the eFiling FAQ, both published on courts.mo.gov. formbook read the Rule 84 pages through Internet Archive copies on 2026-10-21; this build could not open the Internet Archive.
- Whether each federal court runs NextGen CM/ECF Release 1.6 or later was not checked; the AO document's rules are the national NextGen baseline.
