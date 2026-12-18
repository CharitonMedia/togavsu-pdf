# formbook upstream

This folder is a subset of formbook, the court-filing template collection by David Awad.

- Upstream: https://github.com/davidawad/formbook (GPL-3.0; fonts under the licenses in each font folder)
- Commit: `97de24f56d7b6df3772bc7ae155908c412632a59` (Dec 17 2026)
- Included: LICENSE, README.md, lib/, schema/, data/checks-default.yaml, the Missouri state and
  federal court folders, the Eighth Circuit Court of Appeals and Bankruptcy Appellate Panel folders,
  and the fonts those templates use (Liberation Serif and Sans, TeX Gyre Schola and Termes).
- Left out: every PDF (filed exemplars and rendered outputs), other courts, tools, and the rest of
  the fonts, to keep the module image small. Nothing inside the included files was changed.

formbook marks its courts as machine-checked, not reviewed by a lawyer. Check every output against
the court's current rules before filing.
