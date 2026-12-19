package server

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// settings reads the module's settings from the core (getModuleSettings, as the
// module), over the manifest's defaults. When the core can't answer, the shipped
// defaults apply, so a job never runs on a number the firm didn't set or ship.
func (s *Server) settings(ctx context.Context) map[string]string {
	out, _ := s.readSettings(ctx)
	return out
}

// readSettings is settings, with the error when the core couldn't answer (the values
// are then the shipped defaults). A step that destroys data by a setting uses it, so a
// failed read never stands in for the firm's value.
func (s *Server) readSettings(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range s.defaults {
		out[k] = v
	}
	var rows []struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	}
	if err := s.coreCall(ctx, http.MethodGet, "/api/v1/modules/"+moduleID+"/settings", "", nil, &rows); err != nil {
		return out, err
	}
	for _, r := range rows {
		if _, ok := s.defaults[r.Key]; !ok || len(r.Value) == zero || string(r.Value) == "null" {
			continue
		}
		var str string
		if json.Unmarshal(r.Value, &str) == nil {
			out[r.Key] = strings.TrimSpace(str)
			continue
		}
		out[r.Key] = strings.TrimSpace(string(r.Value))
	}
	return out, nil
}

// intSetting is a whole-number setting; a value that doesn't read as one falls back to
// the shipped default.
func intSetting(st map[string]string, defaults map[string]string, key string) int {
	if n, err := strconv.Atoi(st[key]); err == nil {
		return n
	}
	n, _ := strconv.Atoi(defaults[key])
	return n
}

func (s *Server) intSetting(st map[string]string, key string) int {
	return intSetting(st, s.defaults, key)
}

func (s *Server) boolSetting(st map[string]string, key string) bool {
	if b, err := strconv.ParseBool(st[key]); err == nil {
		return b
	}
	b, _ := strconv.ParseBool(s.defaults[key])
	return b
}

// maxInput is the max_input_mb setting in bytes.
func (s *Server) maxInput(st map[string]string) int64 {
	return int64(s.intSetting(st, "max_input_mb")) << megabyteShift
}

// engineLimits are the engine limits raio-serverd takes, from settings.
func (s *Server) engineLimits(st map[string]string) map[string]int {
	return map[string]int{
		"engine_max_heap_mb":  s.intSetting(st, "engine_max_heap_mb"),
		"engine_idle_minutes": s.intSetting(st, "engine_idle_minutes"),
		"node_lane_max_mb":    s.intSetting(st, "node_lane_max_mb"),
	}
}

// EngineEnv is the engine limits as raio-serverd's start environment, from the shipped
// defaults (the core may not answer yet when the container starts).
func EngineEnv() map[string]string {
	d, err := pdf.SettingDefaults()
	if err != nil {
		return nil
	}
	return map[string]string{
		"RAIO_ENGINE_MAX_HEAP_MB":  d["engine_max_heap_mb"],
		"RAIO_ENGINE_IDLE_MINUTES": d["engine_idle_minutes"],
		"RAIO_NODE_LANE_MAX_MB":    d["node_lane_max_mb"],
	}
}

// pushLimits sends the engine limits to raio-serverd when they changed since the last
// push, or when the raio-serverd process changed since then: a process the supervisor
// starts again begins with the shipped defaults, so it is configured again. A process
// is told apart by its per-start token.
func (s *Server) pushLimits(ctx context.Context, st map[string]string) {
	want := s.engineLimits(st)
	instance := ""
	if s.c.Serverd != nil && s.c.Serverd.Endpoint != nil {
		base, token, err := s.c.Serverd.Endpoint(ctx)
		if err != nil {
			s.logf("pdf: engine limits not sent: %v", err)
			return
		}
		instance = base + " " + token
	}
	s.cfgMu.Lock()
	same := s.limitsInstance == instance && len(s.lastLimits) == len(want)
	for k, v := range want {
		if s.lastLimits[k] != v {
			same = false
		}
	}
	s.cfgMu.Unlock()
	if same {
		return
	}
	if err := s.c.Serverd.Configure(ctx, want); err != nil {
		s.logf("pdf: engine limits not sent: %v", err)
		return
	}
	s.cfgMu.Lock()
	s.lastLimits, s.limitsInstance = want, instance
	s.cfgMu.Unlock()
}

// ensureLimits gives the running raio-serverd the firm's engine limits if it doesn't
// have them yet: one the supervisor started (it starts with the shipped defaults) is
// configured before the first engine call reaches it. Once a process has them, this
// reads no settings.
func (s *Server) ensureLimits(ctx context.Context) {
	if s.c.Serverd == nil || s.c.Serverd.Endpoint == nil {
		return
	}
	base, token, err := s.c.Serverd.Endpoint(ctx)
	if err != nil {
		return
	}
	s.cfgMu.Lock()
	current := s.lastLimits != nil && s.limitsInstance == base+" "+token
	s.cfgMu.Unlock()
	if !current {
		s.pushFirmLimits(ctx)
	}
}

// pushFirmLimits reads the firm's settings and sends its engine limits. When the core
// can't answer it sends nothing, so the next engine call or job tries again instead of
// the shipped defaults standing as the firm's limits.
func (s *Server) pushFirmLimits(ctx context.Context) {
	st, err := s.readSettings(ctx)
	if err != nil {
		s.logf("pdf: engine limits not sent, settings unread: %v", err)
		return
	}
	s.pushLimits(ctx, st)
}

// settingView is one setting on the admin settings page and in getSettings.
type settingView struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Type    string `json:"type"`
	Value   string `json:"value"`
	Default string `json:"default"`
}

func (s *Server) settingViews(ctx context.Context) ([]settingView, error) {
	raw, err := pdf.Manifest()
	if err != nil {
		return nil, err
	}
	m, err := modulekit.ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	st := s.settings(ctx)
	out := make([]settingView, zero, len(m.Settings))
	for _, sp := range m.Settings {
		out = append(out, settingView{Key: sp.Key, Label: sp.Label, Type: sp.Type, Value: st[sp.Key], Default: sp.Default})
	}
	return out, nil
}

// getSettings lists the module's settings with their values and shipped defaults.
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request, v viewer) {
	views, err := s.settingViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": views})
}

// saveSettings saves settings as the admin (putOwnModuleSettings). Each value is checked
// against the manifest's type first; whole numbers must be positive.
func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request, v viewer) {
	in := map[string]any{}
	if err := readJSON(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := s.settingViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	types := map[string]string{}
	for _, sv := range views {
		types[sv.Key] = sv.Type
	}
	// The core takes every value as text and checks it against the manifest's type.
	body := map[string]string{}
	keys := make([]string, zero, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t, ok := types[k]
		if !ok {
			s.fail(w, r, invalid("There is no setting named "+k+"."))
			return
		}
		val := strings.TrimSpace(asString(in[k]))
		switch t {
		case "int":
			n, err := strconv.Atoi(val)
			if err != nil || n < one {
				s.fail(w, r, invalid("The setting "+k+" takes a whole number above zero."))
				return
			}
			body[k] = strconv.Itoa(n)
		case "bool":
			b, err := strconv.ParseBool(val)
			if err != nil {
				s.fail(w, r, invalid("The setting "+k+" is on or off (true or false)."))
				return
			}
			body[k] = strconv.FormatBool(b)
		default:
			if val == "" {
				s.fail(w, r, invalid("The setting "+k+" can't be empty."))
				return
			}
			body[k] = val
		}
	}
	if len(body) == zero {
		s.fail(w, r, invalid("Name at least one setting to save."))
		return
	}
	if err := s.coreCall(r.Context(), http.MethodPut, "/api/v1/modules/"+moduleID+"/own-settings", v.Token, body, nil); err != nil {
		s.fail(w, r, err)
		return
	}
	s.pushFirmLimits(r.Context())
	s.jobs.wake()
	views, err = s.settingViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.done(w, r, http.StatusOK, "", map[string]any{"data": views})
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -one, floatBits)
	case nil:
		return ""
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// getAppConfig answers the module settings the app reads, for every firm user.
func (s *Server) getAppConfig(w http.ResponseWriter, r *http.Request, v viewer) {
	st := s.settings(r.Context())
	langs := []string{}
	for _, l := range strings.Split(st["ocr_languages"], ",") {
		if l = strings.TrimSpace(l); l != "" {
			langs = append(langs, l)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"default_pack":              st["default_pack"],
		"ocr_languages":             langs,
		"large_doc_threshold_bytes": int64(s.intSetting(st, "large_doc_threshold_mb")) << megabyteShift,
		"node_lane_max_bytes":       int64(s.intSetting(st, "node_lane_max_mb")) << megabyteShift,
		"max_input_bytes":           s.maxInput(st),
	})
}
