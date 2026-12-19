package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Firm values over a court pack, ported from raio/packages/rules/src/firmSettings.ts
// (applyFirmOverrides' pointer and write rules, resetFirmValue) so the values the server
// stores are the ones @raiopdf/rules would keep for the same request. The merge, its
// citations and the loader's field checks stay in @raiopdf/rules; the server checks the
// pointers, the JSON kinds and the loader's cross-field rule. Keep the two in step:
// firmSettings.test.ts's resetFirmValue cases are the reference cases in
// firmvalues_test.go.

// override is one stored firm value, in the order it was set.
type override struct {
	Pointer string
	Value   any // decoded with UseNumber
}

// packValueError is a firm value the merge refuses.
func packValueError(msg string) error {
	return &apiError{Status: http.StatusUnprocessableEntity, Code: "INVALID_PACK_VALUE", Msg: msg}
}

// protectedPointers name the pack itself.
var protectedPointers = map[string]bool{"/id": true, "/schemaVersion": true}

var (
	indexToken = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)
	badEscape  = regexp.MustCompile(`~([^01]|$)`)
)

// decodeJSON decodes with numbers kept exact.
func decodeJSON(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if d.More() {
		return nil, errors.New("trailing data after the JSON value")
	}
	return v, nil
}

// cloneJSON deep-copies a decoded JSON value.
func cloneJSON(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = cloneJSON(x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = cloneJSON(x)
		}
		return out
	default:
		return v
	}
}

// parsePointer splits an RFC 6901 JSON pointer (firmSettings.ts parseJsonPointer).
func parsePointer(p string) ([]string, error) {
	if p == "" {
		return nil, errors.New("The pointer must name a value inside the pack, not the whole pack.")
	}
	if !strings.HasPrefix(p, "/") {
		return nil, errors.New("The pointer " + strconv.Quote(p) + " must start with \"/\".")
	}
	parts := strings.Split(p[one:], "/")
	for i, t := range parts {
		if badEscape.MatchString(t) {
			return nil, errors.New("The pointer " + strconv.Quote(p) + " has an invalid \"~\" escape.")
		}
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	return parts, nil
}

// safeTokens is parsePointer, or no tokens for a malformed pointer.
func safeTokens(p string) []string {
	t, err := parsePointer(p)
	if err != nil {
		return []string{}
	}
	return t
}

// formatPointer builds a pointer from tokens.
func formatPointer(tokens []string) string {
	var b strings.Builder
	for _, t := range tokens {
		b.WriteString("/")
		b.WriteString(strings.ReplaceAll(strings.ReplaceAll(t, "~", "~0"), "/", "~1"))
	}
	return b.String()
}

// arrayIndex is a list position by index, or by constraint id where allowID.
func arrayIndex(list []any, token string, allowID bool) (int, bool) {
	if indexToken.MatchString(token) {
		n, err := strconv.Atoi(token)
		return n, err == nil
	}
	if allowID {
		for i, e := range list {
			if m, ok := e.(map[string]any); ok && m["id"] == token {
				return i, true
			}
		}
	}
	return zero, false
}

// constraintSlot is true for the token that names one constraint (/constraints/<here>).
func constraintSlot(tokens []string, at int) bool {
	return at == one && len(tokens) > zero && tokens[zero] == "constraints"
}

// readAt finds the value the tokens name.
func readAt(root any, tokens []string) (any, bool) {
	cur := root
	for i, t := range tokens {
		switch c := cur.(type) {
		case []any:
			n, ok := arrayIndex(c, t, constraintSlot(tokens, i))
			if !ok || n >= len(c) {
				return nil, false
			}
			cur = c[n]
		case map[string]any:
			next, ok := c[t]
			if !ok {
				return nil, false
			}
			cur = next
		default:
			return nil, false
		}
	}
	return cur, true
}

func unsafeKey(k string) bool { return k == "__proto__" || k == "prototype" || k == "constructor" }

// writeAt sets the value the tokens name ("-" appends to a list).
func writeAt(root map[string]any, tokens []string, value any) error {
	var cur any = root
	for i, t := range tokens {
		last := i == len(tokens)-one
		where := formatPointer(tokens[:i+one])
		switch c := cur.(type) {
		case []any:
			if t == "-" {
				if !last {
					return errors.New(where + ": \"-\" can only end a pointer")
				}
				// A list grows in place only through its parent; see appendAt.
				return appendAt(root, tokens[:i], value)
			}
			n, ok := arrayIndex(c, t, constraintSlot(tokens, i))
			if !ok {
				return errors.New(where + ": " + strconv.Quote(t) + " is not an index or constraint id in this list")
			}
			if n >= len(c) {
				return errors.New(where + ": index " + strconv.Itoa(n) + " is past the end of the list (use \"-\" to add an item)")
			}
			if last {
				c[n] = value
				return nil
			}
			cur = c[n]
		case map[string]any:
			if unsafeKey(t) {
				return errors.New(where + ": " + strconv.Quote(t) + " is not a pack field")
			}
			if last {
				c[t] = value
				return nil
			}
			next, ok := c[t]
			if !ok {
				return errors.New(where + " does not exist in this pack")
			}
			cur = next
		default:
			return errors.New(where + ": the value above it is not an object or list")
		}
	}
	return nil
}

// appendAt appends value to the list at tokens.
func appendAt(root map[string]any, tokens []string, value any) error {
	list, ok := readAt(root, tokens)
	l, isList := list.([]any)
	if !ok || !isList {
		return errors.New(formatPointer(tokens) + " is not a list")
	}
	return writeAt(root, tokens, append(l, value))
}

// removeAt takes the value at tokens out of its parent object or list.
func removeAt(root any, tokens []string) bool {
	if len(tokens) == zero {
		return false
	}
	parent, ok := readAt(root, tokens[:len(tokens)-one])
	if !ok {
		return false
	}
	key := tokens[len(tokens)-one]
	switch p := parent.(type) {
	case []any:
		n, ok := arrayIndex(p, key, len(tokens) == two && tokens[zero] == "constraints")
		if !ok || n >= len(p) {
			return false
		}
		shorter := append(p[:n:n], p[n+one:]...)
		m, isMap := root.(map[string]any)
		return isMap && writeAt(m, tokens[:len(tokens)-one], shorter) == nil
	case map[string]any:
		delete(p, key)
		return true
	}
	return false
}

// canonicalTokens names a constraint given by its index by its id in pack, so both
// spellings of one firm value compare equal.
func canonicalTokens(pack any, tokens []string) []string {
	out := append([]string(nil), tokens...)
	if len(out) >= two && out[zero] == "constraints" && indexToken.MatchString(out[one]) {
		if m, ok := pack.(map[string]any); ok {
			if list, ok := m["constraints"].([]any); ok {
				if n, err := strconv.Atoi(out[one]); err == nil && n < len(list) {
					if c, ok := list[n].(map[string]any); ok {
						if id, ok := c["id"].(string); ok {
							out[one] = id
						}
					}
				}
			}
		}
	}
	return out
}

// appendedConstraintID is the id of the constraint a "/constraints/-" value adds.
func appendedConstraintID(tokens []string, value any) (string, bool) {
	if len(tokens) != two || tokens[zero] != "constraints" || tokens[one] != "-" {
		return "", false
	}
	m, ok := value.(map[string]any)
	if !ok {
		return "", false
	}
	id, ok := m["id"].(string)
	return id, ok && id != ""
}

func hasPrefixTokens(tokens, prefix []string) bool {
	if len(tokens) < len(prefix) {
		return false
	}
	for i := range prefix {
		if tokens[i] != prefix[i] {
			return false
		}
	}
	return true
}

func sameTokens(a, b []string) bool { return len(a) == len(b) && hasPrefixTokens(a, b) }

// mergeValues writes the overrides over a copy of base in order, refusing what
// applyFirmOverrides refuses before its loader validation: a malformed or protected
// pointer, a place the pack doesn't hold, a value of another JSON kind, a constraint id
// added twice, a firm value a later one took away, and a merged pack that breaks the
// loader's cross-field rule. It answers the merged pack.
func mergeValues(base map[string]any, overrides []override) (map[string]any, error) {
	working := cloneJSON(base).(map[string]any)
	delete(working, "firmSettings")
	for _, o := range overrides {
		tokens, err := parsePointer(o.Pointer)
		if err != nil {
			return nil, invalid(err.Error())
		}
		if protectedPointers[formatPointer(tokens)] {
			return nil, invalid(formatPointer(tokens) + " names the pack itself and can't be changed; copy the pack into a firm pack instead.")
		}
		if id, ok := appendedConstraintID(tokens, o.Value); ok {
			if _, found := readAt(working, []string{"constraints", id}); found {
				return nil, packValueError("A constraint with the id " + strconv.Quote(id) + " is already in this pack; change it at /constraints/" + id + " instead.")
			}
		} else {
			old, found := readAt(working, tokens)
			if !found {
				return nil, packValueError("The pack has no value at " + o.Pointer + ".")
			}
			if !sameKind(old, o.Value) {
				return nil, packValueError("The new value for " + o.Pointer + " must be the same kind of value as the pack's.")
			}
		}
		if err := writeAt(working, tokens, cloneJSON(o.Value)); err != nil {
			return nil, packValueError(err.Error())
		}
	}
	for _, o := range overrides {
		tokens := safeTokens(o.Pointer)
		if len(tokens) > zero && tokens[len(tokens)-one] == "-" {
			continue
		}
		if _, found := readAt(working, tokens); !found {
			return nil, packValueError(o.Pointer + " is not a field of the pack once the later firm values are applied.")
		}
	}
	if err := crossFieldRules(working); err != nil {
		return nil, err
	}
	return working, nil
}

// crossFieldRules are the pack loader's rules across fields (packLoader.ts
// validateJurisdictionPack): recommendedMaxFileBytes is no larger than maxFileBytes.
func crossFieldRules(pack map[string]any) error {
	most, okMost := asNumber(pack["maxFileBytes"])
	rec, okRec := asNumber(pack["recommendedMaxFileBytes"])
	if okMost && okRec && rec > most {
		return packValueError("recommendedMaxFileBytes must be less than or equal to maxFileBytes.")
	}
	return nil
}

func asNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	}
	return float64(zero), false
}

// valueWithBundledField is the value an override at outer holds with the field at inner
// (inside it) set back to the bundled pack's value, or taken out where the bundled pack
// has none. ok is false when the field can't be reached.
func valueWithBundledField(base map[string]any, outer []string, value any, inner []string) (any, bool) {
	root := cloneJSON(base).(map[string]any)
	delete(root, "firmSettings")
	if err := writeAt(root, outer, cloneJSON(value)); err != nil {
		return nil, false
	}
	if bundled, found := readAt(base, inner); found {
		if err := writeAt(root, inner, cloneJSON(bundled)); err != nil {
			return nil, false
		}
	} else if !removeAt(root, inner) {
		return nil, false
	}
	out, found := readAt(root, outer)
	return out, found
}

// resetOverrides is resetFirmValue: it drops every firm value at the pointer (a
// constraint by index or by id), every firm value inside it, and the constraint a
// "/constraints/-" value added when /constraints/<its id> is named; a firm value of an
// object that holds the field keeps its other values and takes the bundled value for
// this one. removed says whether anything changed. The caller checks the result with
// mergeValues.
func resetOverrides(base map[string]any, overrides []override, pointer string) ([]override, bool, error) {
	target, err := parsePointer(pointer)
	if err != nil {
		return nil, false, invalid(err.Error())
	}
	var reference any = base
	if merged, err := mergeValues(base, overrides); err == nil {
		reference = merged
	}
	targetTokens := canonicalTokens(reference, target)
	remaining := make([]override, zero, len(overrides))
	for _, o := range overrides {
		tokens := canonicalTokens(reference, safeTokens(o.Pointer))
		if o.Pointer == pointer || sameTokens(tokens, targetTokens) {
			continue
		}
		if len(targetTokens) > zero && len(tokens) > len(targetTokens) && hasPrefixTokens(tokens, targetTokens) {
			continue
		}
		if id, ok := appendedConstraintID(safeTokens(o.Pointer), o.Value); ok &&
			len(target) == two && target[zero] == "constraints" && target[one] == id {
			continue
		}
		remaining = append(remaining, o)
	}
	rewritten := false
	for i, o := range remaining {
		tokens := canonicalTokens(reference, safeTokens(o.Pointer))
		if len(tokens) >= len(targetTokens) || !hasPrefixTokens(targetTokens, tokens) {
			continue
		}
		value, ok := valueWithBundledField(base, tokens, o.Value, targetTokens)
		if !ok {
			continue
		}
		rewritten = true
		remaining[i] = override{Pointer: o.Pointer, Value: value}
	}
	return remaining, rewritten || len(remaining) != len(overrides), nil
}
