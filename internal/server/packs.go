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
	"strconv"
	"strings"
	"time"
)

// Court packs: RaioPDF's bundled packs (raio/packages/rules/data in the image), each
// checked against packs.manifest.json's SHA-256 before it is served, plus firm packs an
// admin copied. Every value in a pack is a firm setting: firm values are stored here
// (pack_overrides) and returned beside the pack; @raiopdf/rules merges them, so the
// server never re-implements a legal rule.

// DefaultPacksDir is where the image puts the bundled packs.
const DefaultPacksDir = "/opt/togavsu-pdf/payload/rules/data"

var packID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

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
	rows, err := s.c.DB.QueryContext(ctx, `SELECT pointer, value, changed_by, changed_at FROM pack_overrides WHERE pack_id = $1 ORDER BY pointer`, id)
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

// pointerTokens splits an RFC 6901 JSON pointer.
func pointerTokens(p string) ([]string, bool) {
	if !strings.HasPrefix(p, "/") {
		return nil, false
	}
	parts := strings.Split(p[one:], "/")
	for i, t := range parts {
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	return parts, true
}

// resolvePointer finds the value a pointer names in a decoded document.
func resolvePointer(doc any, p string) (any, bool) {
	toks, ok := pointerTokens(p)
	if !ok {
		return nil, false
	}
	cur := doc
	for _, t := range toks {
		switch c := cur.(type) {
		case map[string]any:
			next, ok := c[t]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(t)
			if err != nil || i < zero || i >= len(c) || strconv.Itoa(i) != t {
				return nil, false
			}
			cur = c[i]
		default:
			return nil, false
		}
	}
	return cur, true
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
	case float64:
		_, ok := val.(float64)
		return ok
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

// setPackValues stores firm values for places in a pack (admin). Each pointer must name
// a value the pack holds; the identity fields stay the pack's own.
func (s *Server) setPackValues(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	id := r.PathValue("id")
	raw, _, err := s.pack(ctx, id)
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
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		s.fail(w, r, err)
		return
	}
	for _, pv := range in {
		if pv.Pointer == "/id" || pv.Pointer == "/schemaVersion" {
			s.fail(w, r, invalid("A pack's id and schema version can't change."))
			return
		}
		old, ok := resolvePointer(doc, pv.Pointer)
		if !ok {
			s.fail(w, r, invalid("The pack has no value at "+pv.Pointer+"."))
			return
		}
		var val any
		if len(pv.Value) == zero || json.Unmarshal(pv.Value, &val) != nil {
			s.fail(w, r, invalid("Give the new value for "+pv.Pointer+" as JSON."))
			return
		}
		if !sameKind(old, val) {
			s.fail(w, r, invalid("The new value for "+pv.Pointer+" must be the same kind of value as the pack's."))
			return
		}
	}
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	now := s.now()
	for _, pv := range in {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO pack_overrides (pack_id, pointer, value, changed_by, changed_at) VALUES ($1,$2,$3,$4,$5)
ON CONFLICT (pack_id, pointer) DO UPDATE SET value = EXCLUDED.value, changed_by = EXCLUDED.changed_by, changed_at = EXCLUDED.changed_at`,
			id, pv.Pointer, string(pv.Value), v.UserID, now); err != nil {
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

// resetPackValue removes one firm value (admin): the pack's own value applies again.
func (s *Server) resetPackValue(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	id := r.PathValue("id")
	if _, _, err := s.pack(ctx, id); err != nil {
		s.fail(w, r, err)
		return
	}
	pointer := r.URL.Query().Get("pointer")
	if pointer == "" && isForm(r) {
		pointer = r.PostFormValue("pointer")
	}
	res, err := s.c.DB.ExecContext(ctx, `DELETE FROM pack_overrides WHERE pack_id = $1 AND pointer = $2`, id, pointer)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == zero64 {
		s.fail(w, r, notFound())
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

// createFirmPack copies a pack, as shipped, into a firm pack with its own id and name
// (admin), for a court no bundled pack covers.
func (s *Server) createFirmPack(w http.ResponseWriter, r *http.Request, v viewer) {
	ctx := r.Context()
	var in firmPackInput
	if err := readJSON(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	in.ID, in.Name = strings.TrimSpace(in.ID), strings.TrimSpace(in.Name)
	if !packID.MatchString(in.ID) {
		s.fail(w, r, invalid("A pack id is lower-case letters, digits and hyphens."))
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
	raw, _, err := s.pack(ctx, in.From)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		s.fail(w, r, err)
		return
	}
	doc["id"], doc["name"] = in.ID, in.Name
	body, err := json.Marshal(doc)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.c.DB.ExecContext(ctx, `INSERT INTO firm_packs (id, name, source_pack_id, pack, created_by, created_at) VALUES ($1,$2,$3,$4,$5,$6)`,
		in.ID, in.Name, in.From, string(body), v.UserID, s.now()); err != nil {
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
