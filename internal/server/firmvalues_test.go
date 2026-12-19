package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The reference cases are firmSettings.test.ts's ("resetFirmValue" and the added
// constraints case), on the same bundled pack: the Go side must keep the same firm values
// @raiopdf/rules keeps for the same stored values.

const mb = 1_000_000

func missouriPack(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "raio", "packages", "rules", "data", "missouri-efiling.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := decodeJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v.(map[string]any)
}

// jv decodes a JSON literal the way stored values are decoded.
func jv(t *testing.T, s string) any {
	t.Helper()
	v, err := decodeJSON([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func ov(t *testing.T, pointer, value string) override {
	return override{Pointer: pointer, Value: jv(t, value)}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func sameOverrides(t *testing.T, got, want []override) {
	t.Helper()
	if asJSON(t, got) != asJSON(t, want) {
		t.Fatalf("overrides:\n got  %s\n want %s", asJSON(t, got), asJSON(t, want))
	}
}

func at(t *testing.T, pack map[string]any, pointer string) any {
	t.Helper()
	v, ok := readAt(pack, safeTokens(pointer))
	if !ok {
		t.Fatalf("no value at %s", pointer)
	}
	return v
}

func reset(t *testing.T, base map[string]any, overrides []override, pointer string) ([]override, map[string]any) {
	t.Helper()
	remaining, removed, err := resetOverrides(base, overrides, pointer)
	if err != nil || !removed {
		t.Fatalf("reset %s: removed %v, %v", pointer, removed, err)
	}
	merged, err := mergeValues(base, remaining)
	if err != nil {
		t.Fatalf("reset %s leaves values that don't merge: %v", pointer, err)
	}
	return remaining, merged
}

func TestResetRestoresOnePointerAndKeepsTheOthers(t *testing.T) {
	base := missouriPack(t)
	overrides := []override{ov(t, "/maxFileBytes", "6000000"), ov(t, "/ocr/stance", `"required"`)}
	remaining, pack := reset(t, base, overrides, "/maxFileBytes")
	sameOverrides(t, remaining, overrides[1:])
	if asJSON(t, at(t, pack, "/maxFileBytes")) != "7000000" || at(t, pack, "/ocr/stance") != "required" {
		t.Fatalf("pack after reset: max %v, ocr %v", pack["maxFileBytes"], pack["ocr"])
	}
}

func TestResetAConstraintSetByIndexOrByID(t *testing.T) {
	base := missouriPack(t)
	bundled := at(t, base, "/constraints/page-size-orientation/authority")
	overrides := []override{
		ov(t, "/constraints/0/authority", `"Testcounty Rule 1"`),
		ov(t, "/constraints/page-size-orientation/authority", `"Testcounty Rule 2"`),
		ov(t, "/constraints/file-size/authority", `"Testcounty Rule 3"`),
	}
	for _, pointer := range []string{"/constraints/page-size-orientation/authority", "/constraints/0/authority"} {
		remaining, pack := reset(t, base, overrides, pointer)
		sameOverrides(t, remaining, overrides[2:])
		if at(t, pack, "/constraints/page-size-orientation/authority") != bundled {
			t.Fatalf("%s: the constraint's authority is not the bundled one", pointer)
		}
		// Failure path: the other constraint's firm value stays.
		if at(t, pack, "/constraints/file-size/authority") != "Testcounty Rule 3" {
			t.Fatalf("%s: another constraint's firm value went too", pointer)
		}
	}
}

func TestResetAFieldAnEarlierObjectValueAlsoSet(t *testing.T) {
	base := missouriPack(t)
	ocr := cloneJSON(base["ocr"]).(map[string]any)
	ocr["stance"], ocr["note"] = "required", "Testcounty wants searchable text."
	overrides := []override{{Pointer: "/ocr", Value: ocr}, ov(t, "/ocr/stance", `"accepted"`)}
	remaining, pack := reset(t, base, overrides, "/ocr/stance")
	if at(t, pack, "/ocr/stance") != at(t, base, "/ocr/stance") {
		t.Fatalf("stance after reset: %v", at(t, pack, "/ocr/stance"))
	}
	// Failure path: the object's other firm values stay, with who and when (the caller
	// keeps them; the pointer and its place are unchanged).
	if at(t, pack, "/ocr/note") != "Testcounty wants searchable text." {
		t.Fatalf("the object's other firm value went: %v", at(t, pack, "/ocr/note"))
	}
	want := cloneJSON(ocr).(map[string]any)
	want["stance"] = at(t, base, "/ocr/stance")
	sameOverrides(t, remaining, []override{{Pointer: "/ocr", Value: want}})

	// A parent value alone: resetting the field still restores it.
	alone, pack := reset(t, base, overrides[:1], "/ocr/stance")
	if at(t, pack, "/ocr/stance") != at(t, base, "/ocr/stance") || len(alone) != 1 {
		t.Fatalf("parent alone: %v", asJSON(t, alone))
	}
}

func TestResetAnObjectWithTheFirmValuesInsideIt(t *testing.T) {
	base := missouriPack(t)
	ocr := cloneJSON(base["ocr"]).(map[string]any)
	ocr["stance"] = "required"
	overrides := []override{
		{Pointer: "/ocr", Value: ocr},
		ov(t, "/ocr/stance", `"accepted"`),
		ov(t, "/constraints/0/authority", `"Testcounty Rule 1"`),
		ov(t, "/maxFileBytes", "6000000"),
	}
	remaining, pack := reset(t, base, overrides, "/ocr")
	sameOverrides(t, remaining, overrides[2:])
	if asJSON(t, pack["ocr"]) != asJSON(t, base["ocr"]) {
		t.Fatalf("ocr after reset: %v", pack["ocr"])
	}

	// A constraint named by its id takes the values set by its index with it.
	remaining, pack = reset(t, base, overrides, "/constraints/page-size-orientation")
	if at(t, pack, "/constraints/0/authority") != at(t, base, "/constraints/0/authority") {
		t.Fatal("the constraint's authority is not the bundled one")
	}
	// Failure path: values outside the reset object stay.
	sameOverrides(t, remaining, []override{overrides[0], overrides[1], overrides[3]})
	if asJSON(t, pack["maxFileBytes"]) != "6000000" {
		t.Fatalf("max after reset: %v", pack["maxFileBytes"])
	}
}

func TestResetAddedConstraintsOneAtATime(t *testing.T) {
	base := missouriPack(t)
	firm := func(id, authority string) override {
		return ov(t, "/constraints/-", `{"id":"`+id+`","label":"Testcounty cover sheet","kind":"rule","authority":"`+authority+`","lastVerified":"2026-12-18","applicability":{"scope":"varies"}}`)
	}
	overrides := []override{firm("testcounty-cover-sheet", "Testcounty Local Rule 9"), firm("testcounty-exhibit-tabs", "Testcounty Local Rule 10")}
	remaining, pack := reset(t, base, overrides, "/constraints/testcounty-cover-sheet")
	sameOverrides(t, remaining, overrides[1:])
	if _, ok := readAt(pack, []string{"constraints", "testcounty-cover-sheet"}); ok {
		t.Fatal("the reset constraint is still in the pack")
	}
	if _, ok := readAt(pack, []string{"constraints", "testcounty-exhibit-tabs"}); !ok {
		t.Fatal("the other added constraint went too")
	}
	// Failure path: the same id twice is refused, as is an id the pack already has.
	if _, err := mergeValues(base, []override{overrides[0], overrides[0]}); err == nil || !strings.Contains(err.Error(), "already in this pack") {
		t.Fatalf("an id added twice: %v", err)
	}
	if _, err := mergeValues(base, []override{firm("file-size", "Rule 9")}); err == nil {
		t.Fatal("an id the pack has was added")
	}
}

func TestResetNothingAndRefusals(t *testing.T) {
	base := missouriPack(t)
	// A pointer with no firm value removes nothing.
	if _, removed, err := resetOverrides(base, nil, "/maxFileBytes"); err != nil || removed {
		t.Fatalf("nothing to reset: removed %v, %v", removed, err)
	}
	// A reset that would leave the pack invalid: the bundled maximum is below the firm's
	// recommended size.
	overrides := []override{ov(t, "/maxFileBytes", "12000000"), ov(t, "/recommendedMaxFileBytes", "10000000")}
	if _, err := mergeValues(base, overrides); err != nil {
		t.Fatalf("the firm values merge: %v", err)
	}
	remaining, removed, err := resetOverrides(base, overrides, "/maxFileBytes")
	if err != nil || !removed {
		t.Fatalf("reset: %v %v", removed, err)
	}
	if _, err := mergeValues(base, remaining); err == nil || !strings.Contains(err.Error(), "recommendedMaxFileBytes") {
		t.Fatalf("an invalid reset was accepted: %v", err)
	}
	// A malformed pointer.
	if _, _, err := resetOverrides(base, nil, "maxFileBytes"); err == nil {
		t.Fatal("a malformed pointer was accepted")
	}
}

func TestMergeValuesRefusals(t *testing.T) {
	base := missouriPack(t)
	for _, c := range []struct {
		name string
		in   []override
		want string
	}{
		{"protected", []override{ov(t, "/id", `"other"`)}, "names the pack itself"},
		{"no such place", []override{ov(t, "/noSuchRule", "1")}, "no value at"},
		{"past the list", []override{ov(t, "/constraints/99/label", `"x"`)}, "no value at"},
		{"unknown constraint id", []override{ov(t, "/constraints/nope/label", `"x"`)}, "no value at"},
		{"wrong kind", []override{ov(t, "/maxFileBytes", `"big"`)}, "same kind"},
		{"bad escape", []override{ov(t, "/a~2b", "1")}, "invalid"},
		{"taken away later", []override{ov(t, "/ocr/note", `"x"`), ov(t, "/ocr", `{"stance":"preferred","prepDefault":"on"}`)}, "not a field"},
		{"cross-field", []override{ov(t, "/recommendedMaxFileBytes", "8000000")}, "recommendedMaxFileBytes"},
	} {
		if _, err := mergeValues(base, c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A value by constraint id merges into the constraint, and the base is left alone.
	before := asJSON(t, base)
	merged, err := mergeValues(base, []override{ov(t, "/constraints/file-size/authority", `"Firm rule"`)})
	if err != nil || at(t, merged, "/constraints/2/authority") != "Firm rule" || asJSON(t, base) != before {
		t.Fatalf("merge by id: %v", err)
	}
}

func TestPointers(t *testing.T) {
	tokens, err := parsePointer("/a~1b/c~0d")
	if err != nil || !reflect.DeepEqual(tokens, []string{"a/b", "c~d"}) || formatPointer(tokens) != "/a~1b/c~0d" {
		t.Fatalf("parse: %v %v", tokens, err)
	}
	for _, bad := range []string{"", "a", "/a~", "/a~2"} {
		if _, err := parsePointer(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
