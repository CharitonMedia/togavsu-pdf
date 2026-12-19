package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Court packs: RaioPDF's bundled packs (raio/packages/rules/data in the image), each
// checked against packs.manifest.json's SHA-256 before it is served, plus firm packs an
// admin copied. Every value in a pack is a firm setting: firm values are stored here
// (pack_overrides), in the order they were set, and returned beside the pack;
// @raiopdf/rules merges them and cites them, so the server never re-implements a legal
// rule. Which values are stored after a change or a reset follows firmSettings.ts
// (firmvalues.go).

// DefaultPacksDir is where the image puts the bundled packs (rules/data in the payload).
const DefaultPacksDir = "/usr/lib/togavsu-pdf/payload/rules/data"

var (
	packID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	// firmPackID is firmSettings.ts FIRM_PACK_ID_PATTERN.
	firmPackID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
)

// bundledPacks reads packs.manifest.json.
func (s *Server) bundledPacks() (map[string]struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}, error) {
	raw, err := os.ReadFile(filepath.Join(s.c.PacksDir, "packs.manifest.json"))
	if err != nil {
		return nil, err
	}
	var m struct {
		Packs map[string]struct {
			File   string `json:"file"`
			SHA256 string `json:"sha256"`
		} `json:"packs"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m.Packs, nil
}

// errPackIntegrity is a bundled pack whose bytes don't match its manifest hash.
var errPackIntegrity = &apiError{Status: http.StatusInternalServerError, Code: "PACK_INTEGRITY", Msg: "A bundled court pack failed its integrity check and isn't served."}

// bundledPack reads one bundled pack after its integrity check.
func (s *Server) bundledPack(id string) (json.RawMessage, bool, error) {
	packs, err := s.bundledPacks()
	if err != nil {
		return nil, false, err
	}
	e, ok := packs[id]
	if !ok || filepath.Base(e.File) != e.File {
		return nil, false, nil
	}
	raw, err := os.ReadFile(filepath.Join(s.c.PacksDir, e.File))
	if err != nil {
		return nil, false, err
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != strings.ToLower(e.SHA256) {
		s.logf("pdf: bundled pack %s failed its integrity check", id)
		return nil, false, errPackIntegrity
	}
	return raw, true, nil
}

// pack is a bundled or firm pack by id.
func (s *Server) pack(ctx context.Context, id string) (json.RawMessage, string, error) {
	if !packID.MatchString(id) {
		return nil, "", notFound()
	}
	raw, ok, err := s.bundledPack(id)
	if err != nil {
		return nil, "", err
	}
	if ok {
		return raw, "bundled", nil
	}
	var body string
	err = s.c.DB.QueryRowContext(ctx, `SELECT pack FROM firm_packs WHERE id = $1`, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", notFound()
	}
	if err != nil {
		return nil, "", err
	}
	return json.RawMessage(body), "firm", nil
}

// firmValue is one firm value as the API answers it.
type firmValue struct {
	Pointer       string          `json:"pointer"`
	Value         json.RawMessage `json:"value"`
	ChangedBy     string          `json:"changed_by"`
	ChangedByName string          `json:"changed_by_name"`
	ChangedAt     string          `json:"changed_at"`
}

func (s *Server) firmValues(ctx context.Context, tok, id string) ([]firmValue, error) {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT pointer, value, changed_by, changed_at FROM pack_overrides WHERE pack_id = $1 ORDER BY seq, pointer`, id)
	if err != nil {
		return nil, err
	}
	out := []firmValue{}
	for rows.Next() {
		var f firmValue
		var raw string
		var at time.Time
		if err := rows.Scan(&f.Pointer, &raw, &f.ChangedBy, &at); err != nil {
			rows.Close()
			return nil, err
		}
		f.Value = json.RawMessage(raw)
		f.ChangedAt = at.UTC().Format(time.RFC3339)
		out = append(out, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > zero {
		names := s.userNames(ctx, tok)
		for i := range out {
			out[i].ChangedByName = names[out[i].ChangedBy]
		}
	}
	return out, nil
}

// userNames maps user ids to names from the user directory, as the viewer. A directory
// the core won't answer leaves the names empty.
func (s *Server) userNames(ctx context.Context, tok string) map[string]string {
	type entry struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	list, err := listAll[entry](ctx, s, "/api/v1/user-directory", nil, tok, listCap)
	out := map[string]string{}
	if err != nil {
		return out
	}
	for _, e := range list {
		out[e.ID] = e.Name
	}
	return out
}

// packSummary is one pack in the list.
type packSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	FirmValues int    `json:"firm_values"`
}

func (s *Server) packList(ctx context.Context) ([]packSummary, error) {
	counts := map[string]int{}
	rows, err := s.c.DB.QueryContext(ctx, `SELECT pack_id, count(*) FROM pack_overrides GROUP BY pack_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return nil, err
		}
		counts[id] = n
	}
	rows.Close()
	out := []packSummary{}
	bundled, err := s.bundledPacks()
	if err != nil {
		return nil, err
	}
	ids := make([]string, zero, len(bundled))
	for id := range bundled {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		raw, ok, err := s.bundledPack(id)
		if err != nil || !ok {
			continue // a pack that fails its check isn't offered
		}
		var head struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(raw, &head)
		out = append(out, packSummary{ID: id, Name: head.Name, Source: "bundled", FirmValues: counts[id]})
	}
	rows, err = s.c.DB.QueryContext(ctx, `SELECT id, name FROM firm_packs ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p packSummary
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			return nil, err
		}
		p.Source, p.FirmValues = "firm", counts[p.ID]
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Server) listPacks(w http.ResponseWriter, r *http.Request, v viewer) {
	out, err := s.packList(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// packView is a pack with its firm values.
type packView struct {
	ID         string          `json:"id"`
	Source     string          `json:"source"`
	Pack       json.RawMessage `json:"pack"`
	FirmValues []firmValue     `json:"firm_values"`
}

func (s *Server) packFor(ctx context.Context, tok, id string) (packView, error) {
	raw, source, err := s.pack(ctx, id)
	if err != nil {
		return packView{}, err
	}
	vals, err := s.firmValues(ctx, tok, id)
	if err != nil {
		return packView{}, err
	}
	return packView{ID: id, Source: source, Pack: raw, FirmValues: vals}, nil
}

func (s *Server) getPack(w http.ResponseWriter, r *http.Request, v viewer) {
	pv, err := s.packFor(r.Context(), v.Token, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, pv)
}

// sameKind reports whether a new value has the JSON kind of the value it replaces (a
// value that is null in the pack takes any kind).
func sameKind(old, val any) bool {
	if old == nil {
		return true
	}
	switch old.(type) {
	case map[string]any:
		_, ok := val.(map[string]any)
		return ok
	case []any:
		_, ok := val.([]any)
		return ok
	case string:
		_, ok := val.(string)
		return ok
	case float64, json.Number:
		_, isFloat := val.(float64)
		_, isNumber := val.(json.Number)
		return isFloat || isNumber
	case bool:
		_, ok := val.(bool)
		return ok
	}
	return false
}

type packValueInput struct {
	Pointer string          `json:"pointer"`
	Value   json.RawMessage `json:"value"`
}

// lockPack holds the pack's firm values for this transaction, so changes and resets to
// one pack apply one after another.
func lockPack(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('togavsu-pdf pack ' || $1, 0))`, id)
	return err
}

// storedValues reads a pack's firm values in the order they were set.
func storedValues(ctx context.Context, tx *sql.Tx, id string) ([]override, int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT pointer, value, seq FROM pack_overrides WHERE pack_id = $1 ORDER BY seq, pointer`, id)
	if err != nil {
		return nil, zero64, err
	}
	defer rows.Close()
	var out []override
	var last int64
	for rows.Next() {
		var o override
		var raw string
		if err := rows.Scan(&o.Pointer, &raw, &last); err != nil {
			return nil, zero64, err
		}
		if o.Value, err = decodeJSON([]byte(raw)); err != nil {
			return nil, zero64, err
		}
		out = append(out, o)
	}
	return out, last, rows.Err()
}

// packBase is a pack decoded as the base firm values merge over.
func (s *Server) packBase(ctx context.Context, id string) (map[string]any, error) {
	raw, _, err := s.pack(ctx, id)
	if err != nil {
		return nil, err
	}
	doc, err := decodeJSON(raw)
	if err != nil {
		return nil, err
	}
	m, ok := doc.(map[string]any)
	if !ok {
		return nil, errors.New("pack " + id + " is not a JSON object")
	}
	return m, nil
}

// setPackValues stores firm values for places in a pack (admin), all or nothing. The
// values are checked in order over the firm values already set, as @raiopdf/rules merges
// them (firmvalues.go); a value set again at the same pointer replaces the earlier one
// and moves to the end of the order.
func (s *Server) setPackValues(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	id := r.PathValue("id")
	base, err := s.packBase(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in []packValueInput
	if isForm(r) {
		// A page form sends one pointer and its value as JSON text (or plain text).
		if err := r.ParseForm(); err != nil {
			s.fail(w, r, invalid("The form could not be read."))
			return
		}
		val := []byte(r.PostFormValue("value"))
		if !json.Valid(val) {
			val, _ = json.Marshal(r.PostFormValue("value"))
		}
		in = []packValueInput{{Pointer: r.PostFormValue("pointer"), Value: val}}
	} else if err := readJSON(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(in) == zero {
		s.fail(w, r, invalid("Give at least one value to change: [{\"pointer\", \"value\"}]."))
		return
	}
	news := make([]override, zero, len(in))
	for _, pv := range in {
		tokens, err := parsePointer(pv.Pointer)
		if err != nil {
			s.fail(w, r, invalid(err.Error()))
			return
		}
		if protectedPointers[formatPointer(tokens)] {
			s.fail(w, r, invalid("A pack's id and schema version can't change."))
			return
		}
		if tokens[len(tokens)-one] == "-" {
			s.fail(w, r, invalid("Adding a constraint to a pack isn't a firm value here; copy the pack into a firm pack for a court's own rules."))
			return
		}
		val, err := decodeJSON(pv.Value)
		if len(pv.Value) == zero || err != nil {
			s.fail(w, r, invalid("Give the new value for "+pv.Pointer+" as JSON."))
			return
		}
		news = append(news, override{Pointer: pv.Pointer, Value: val})
	}
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	if err := lockPack(ctx, tx, id); err != nil {
		s.fail(w, r, err)
		return
	}
	stored, last, err := storedValues(ctx, tx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The order the merge will see: what's stored, then the new values; a pointer set
	// again leaves its earlier place.
	final := map[string]int{}
	for i, o := range news {
		final[o.Pointer] = i
	}
	candidate := make([]override, zero, len(stored)+len(news))
	for _, o := range stored {
		if _, again := final[o.Pointer]; !again {
			candidate = append(candidate, o)
		}
	}
	for i, o := range news {
		if final[o.Pointer] == i {
			candidate = append(candidate, o)
		}
	}
	if _, err := mergeValues(base, candidate); err != nil {
		s.fail(w, r, err)
		return
	}
	now := s.now()
	for i, o := range news {
		if final[o.Pointer] != i {
			continue
		}
		last++
		raw, err := json.Marshal(o.Value)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO pack_overrides (pack_id, pointer, value, changed_by, changed_at, seq) VALUES ($1,$2,$3,$4,$5,$6)
ON CONFLICT (pack_id, pointer) DO UPDATE SET value = EXCLUDED.value, changed_by = EXCLUDED.changed_by, changed_at = EXCLUDED.changed_at, seq = EXCLUDED.seq`,
			id, o.Pointer, string(raw), v.UserID, now, last); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		s.fail(w, r, err)
		return
	}
	pv, err := s.packFor(ctx, v.Token, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, id, pv)
}

// resetPackValue resets one value to the bundled one (admin), as resetFirmValue does
// (firmvalues.go): the firm value at the pointer goes, by index or constraint id, with
// every firm value inside it, and a firm value of an object that holds it takes the
// bundled value for that field. Refused when what's left no longer merges; 404 when no
// firm value covers the pointer.
func (s *Server) resetPackValue(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	id := r.PathValue("id")
	base, err := s.packBase(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pointer := r.URL.Query().Get("pointer")
	if pointer == "" && isForm(r) {
		pointer = r.PostFormValue("pointer")
	}
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	if err := lockPack(ctx, tx, id); err != nil {
		s.fail(w, r, err)
		return
	}
	stored, _, err := storedValues(ctx, tx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	remaining, removed, err := resetOverrides(base, stored, pointer)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !removed {
		s.fail(w, r, notFound())
		return
	}
	if _, err := mergeValues(base, remaining); err != nil {
		s.fail(w, r, err)
		return
	}
	kept := map[string]any{}
	for _, o := range remaining {
		kept[o.Pointer] = o.Value
	}
	for _, o := range stored {
		val, ok := kept[o.Pointer]
		if !ok {
			if _, err := tx.ExecContext(ctx, `DELETE FROM pack_overrides WHERE pack_id = $1 AND pointer = $2`, id, o.Pointer); err != nil {
				s.fail(w, r, err)
				return
			}
			continue
		}
		before, _ := json.Marshal(o.Value)
		after, err := json.Marshal(val)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if string(before) != string(after) {
			// Its other values, who set it and when stay; only the reset field changes.
			if _, err := tx.ExecContext(ctx, `UPDATE pack_overrides SET value = $3 WHERE pack_id = $1 AND pointer = $2`, id, o.Pointer, string(after)); err != nil {
				s.fail(w, r, err)
				return
			}
		}
	}
	if err := tx.Commit(); err != nil {
		s.fail(w, r, err)
		return
	}
	pv, err := s.packFor(ctx, v.Token, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, id, pv)
}

type firmPackInput struct {
	From string `json:"from"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// createFirmPack copies a pack into a firm pack with its own id and name (admin), for a
// court no bundled pack covers. The copy holds the source pack with its firm values
// written in, in their order, as plain values (firmSettings.ts copyPackAsFirmPack).
func (s *Server) createFirmPack(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	var in firmPackInput
	if err := readJSON(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	in.ID, in.Name = strings.TrimSpace(in.ID), strings.TrimSpace(in.Name)
	if !firmPackID.MatchString(in.ID) {
		s.fail(w, r, invalid("The new pack id must be 2 to 63 lowercase letters, digits or hyphens, starting with a letter or digit."))
		return
	}
	if in.Name == "" {
		s.fail(w, r, invalid("Give the firm pack a name."))
		return
	}
	if _, _, err := s.pack(ctx, in.ID); err == nil {
		s.fail(w, r, conflict("INVALID_INPUT", "A pack with that id already exists."))
		return
	}
	base, err := s.packBase(ctx, in.From)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	if err := lockPack(ctx, tx, in.From); err != nil {
		s.fail(w, r, err)
		return
	}
	stored, _, err := storedValues(ctx, tx, in.From)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	doc, err := mergeValues(base, stored)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	doc["id"], doc["name"] = in.ID, in.Name
	body, err := json.Marshal(doc)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO firm_packs (id, name, source_pack_id, pack, created_by, created_at) VALUES ($1,$2,$3,$4,$5,$6)`,
		in.ID, in.Name, in.From, string(body), v.UserID, s.now()); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := tx.Commit(); err != nil {
		s.fail(w, r, err)
		return
	}
	pv, err := s.packFor(ctx, v.Token, in.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusCreated, in.ID, pv)
}

// deleteFirmPack removes a firm pack and its firm values (admin). Bundled packs stay.
func (s *Server) deleteFirmPack(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	id := r.PathValue("id")
	res, err := s.c.DB.ExecContext(ctx, `DELETE FROM firm_packs WHERE id = $1`, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == zero64 {
		s.fail(w, r, notFound())
		return
	}
	if _, err := s.c.DB.ExecContext(ctx, `DELETE FROM pack_overrides WHERE pack_id = $1`, id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, id, map[string]any{"id": id, "deleted": true})
}

// packPagePath is a pack's admin page.
func packPagePath(id string) string { return "/admin/packs/" + url.PathEscape(id) }
