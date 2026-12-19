package server

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"time"
)

// Preferences: the values RaioPDF keeps in localStorage on the desktop, kept per user in
// the module schema (the app's opaque-origin frame has no storage of its own). Exhibit
// stamp designs, case profiles, binder presets and filing preferences can also have a
// firm default an admin publishes; a user with no value of their own reads it. Saved
// signatures are per user only and never shared.

// prefKeys are the storage keys RaioPDF uses.
var prefKeys = map[string]bool{
	"raiopdf.exhibit-stamps.v1":             true,
	"raio.caseProfiles.v1":                  true,
	"raiopdf.filingPreferences.v1":          true,
	"raiopdf.uiPreferences.v1":              true,
	"raiopdf.productionLastUsedByPrefix.v1": true,
	"raiopdf:binder-preset:v1":              true,
	"raiopdf.saved-signatures":              true,
	"raiopdf.errorBoundary.reloadAttempts":  true,
}

// firmKeys are the keys that may have a firm default.
var firmKeys = map[string]bool{
	"raiopdf.exhibit-stamps.v1":    true,
	"raio.caseProfiles.v1":         true,
	"raiopdf:binder-preset:v1":     true,
	"raiopdf.filingPreferences.v1": true,
}

func prefKey(r *http.Request) (string, error) {
	k := r.PathValue("key")
	if !prefKeys[k] {
		return "", notFound()
	}
	return k, nil
}

// getPrefs answers the viewer's values, with firm defaults filled in for keys the viewer
// hasn't set.
func (s *Server) getPrefs(w http.ResponseWriter, r *http.Request, v viewer) {
	out, err := s.prefsFor(r.Context(), v.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) prefsFor(ctx context.Context, userID string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := s.c.DB.QueryContext(ctx, `SELECT key, value FROM firm_prefs`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k, val string
		if err := rows.Scan(&k, &val); err != nil {
			rows.Close()
			return nil, err
		}
		if firmKeys[k] {
			out[k] = val
		}
	}
	rows.Close()
	rows, err = s.c.DB.QueryContext(ctx, `SELECT key, value FROM prefs WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, val string
		if err := rows.Scan(&k, &val); err != nil {
			return nil, err
		}
		out[k] = val
	}
	return out, rows.Err()
}

// putPref stores the viewer's value for one key (the raw body, as text).
func (s *Server) putPref(w http.ResponseWriter, r *http.Request, v viewer) {
	k, err := prefKey(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, int64(maxJSONBody)+int64(one)))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(raw) > maxJSONBody {
		s.fail(w, r, &apiError{Status: http.StatusRequestEntityTooLarge, Code: "INVALID_INPUT", Msg: "That value is too large to keep."})
		return
	}
	if _, err := s.c.DB.ExecContext(r.Context(), `
INSERT INTO prefs (user_id, key, value, updated_at) VALUES ($1,$2,$3,$4)
ON CONFLICT (user_id, key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at`, v.UserID, k, string(raw), s.now()); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"key": k})
}

func (s *Server) deletePref(w http.ResponseWriter, r *http.Request, v viewer) {
	k, err := prefKey(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.c.DB.ExecContext(r.Context(), `DELETE FROM prefs WHERE user_id = $1 AND key = $2`, v.UserID, k); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"key": k})
}

// firmPrefView is one firm default.
type firmPrefView struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	SetBy string `json:"set_by"`
	SetAt string `json:"set_at"`
}

func (s *Server) firmPrefList(ctx context.Context) ([]firmPrefView, error) {
	rows, err := s.c.DB.QueryContext(ctx, `SELECT key, value, set_by, set_at FROM firm_prefs ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []firmPrefView{}
	for rows.Next() {
		var f firmPrefView
		var at time.Time
		if err := rows.Scan(&f.Key, &f.Value, &f.SetBy, &at); err != nil {
			return nil, err
		}
		f.SetAt = at.UTC().Format(time.RFC3339)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Server) listFirmPrefs(w http.ResponseWriter, r *http.Request, v viewer) {
	out, err := s.firmPrefList(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// publishFirmPref publishes the admin's own value for a shareable key as the firm
// default. Saved signatures and the other per-user keys are refused.
func (s *Server) publishFirmPref(w http.ResponseWriter, r *http.Request, v viewer) {
	k, err := prefKey(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !firmKeys[k] {
		s.fail(w, r, forbidden("NOT_SHAREABLE", "This preference stays with each person and can't be a firm default."))
		return
	}
	var val string
	err = s.c.DB.QueryRowContext(r.Context(), `SELECT value FROM prefs WHERE user_id = $1 AND key = $2`, v.UserID, k).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		s.fail(w, r, conflict("INVALID_INPUT", "You have no value of your own to publish for this key."))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.c.DB.ExecContext(r.Context(), `
INSERT INTO firm_prefs (key, value, set_by, set_at) VALUES ($1,$2,$3,$4)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, set_by = EXCLUDED.set_by, set_at = EXCLUDED.set_at`, k, val, v.UserID, s.now()); err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, k, map[string]string{"key": k})
}

func (s *Server) deleteFirmPref(w http.ResponseWriter, r *http.Request, v viewer) {
	k, err := prefKey(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.c.DB.ExecContext(r.Context(), `DELETE FROM firm_prefs WHERE key = $1`, k); err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, k, map[string]string{"key": k})
}
