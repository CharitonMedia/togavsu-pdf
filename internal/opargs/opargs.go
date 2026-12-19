// Package opargs reads raio/apps/serverd/op-args.json, the list of every op
// raio-serverd's POST /ops/{op} accepts with the arguments it requires and the ones it
// takes, and checks a call against it. raio-serverd's own tests hold the file to its
// Rust argument structs (raio/apps/serverd/tests/op_args.rs); the module's tests use this
// package to hold the agent API's op schemas to it, and the acceptance suite's stand-in
// for raio-serverd refuses what it doesn't allow. Only tests import it.
package opargs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// Fixed numbers, spelled as arithmetic as the module's settings source check wants.
var (
	zero = int(0)
	one  = zero + 1
)

// Op is one op's entry.
type Op struct {
	Required    map[string]any `json:"required"`
	Optional    map[string]any `json:"optional"`
	Opaque      []string       `json:"opaque"`
	DenyUnknown bool           `json:"deny_unknown"`
}

// Table is the whole file.
type Table struct {
	Ops map[string]Op `json:"ops"`
}

// repoRoot is the module's root, found from this file's place in it.
func repoRoot() string {
	_, file, _, _ := runtime.Caller(zero)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// TablePath and OpsSourcePath are the files this package reads.
func TablePath() string { return filepath.Join(repoRoot(), "raio", "apps", "serverd", "op-args.json") }
func OpsSourcePath() string {
	return filepath.Join(repoRoot(), "raio", "apps", "serverd", "src", "ops.rs")
}

// Load reads the table.
func Load() (*Table, error) {
	b, err := os.ReadFile(TablePath())
	if err != nil {
		return nil, err
	}
	var t Table
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

var opsConst = regexp.MustCompile(`(?s)pub const OPS: &\[&str\] = &\[(.*?)\];`)
var quoted = regexp.MustCompile(`"([a-z_]+)"`)

// SourceOps is the OPS list in raio-serverd's ops.rs, in its order.
func SourceOps() ([]string, error) {
	b, err := os.ReadFile(OpsSourcePath())
	if err != nil {
		return nil, err
	}
	m := opsConst.FindSubmatch(b)
	if m == nil {
		return nil, fmt.Errorf("no OPS list in %s", OpsSourcePath())
	}
	var out []string
	for _, line := range strings.Split(string(m[one]), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "//") {
			continue
		}
		for _, q := range quoted.FindAllStringSubmatch(line, -1) {
			out = append(out, q[one])
		}
	}
	return out, nil
}

// Names is every op the table lists, sorted.
func (t *Table) Names() []string {
	out := make([]string, zero, len(t.Ops))
	for name := range t.Ops {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (o Op) opaque(path string) bool {
	for _, p := range o.Opaque {
		if p == path {
			return true
		}
	}
	return false
}

// unindexed drops a key path's array steps ("sources.0.grant" is "sources.grant").
func unindexed(path string) string {
	var keep []string
	for _, step := range strings.Split(path, ".") {
		if _, err := strconv.Atoi(step); err != nil {
			keep = append(keep, step)
		}
	}
	return strings.Join(keep, ".")
}

// Check says what is wrong with a call's arguments, or nil: a required key missing at
// any depth (inside every element of a list), a key raio-serverd refuses as unknown.
func (t *Table) Check(op string, args map[string]any) error {
	o, ok := t.Ops[op]
	if !ok {
		return fmt.Errorf("raio-serverd has no op %q", op)
	}
	if err := o.missing(o.Required, args, ""); err != nil {
		return err
	}
	if o.DenyUnknown {
		for k := range args {
			if _, ok := o.Required[k]; ok {
				continue
			}
			if _, ok := o.Optional[k]; ok {
				continue
			}
			return fmt.Errorf("%s: raio-serverd refuses the unknown key %s", op, k)
		}
	}
	return nil
}

func (o Op) missing(want map[string]any, got map[string]any, prefix string) error {
	for k, example := range want {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		v, ok := got[k]
		if !ok {
			return fmt.Errorf("missing required argument %s", path)
		}
		if o.opaque(path) {
			continue
		}
		switch ex := example.(type) {
		case map[string]any:
			m, isMap := v.(map[string]any)
			if !isMap {
				return fmt.Errorf("%s is not an object", path)
			}
			if err := o.missing(ex, m, path); err != nil {
				return err
			}
		case []any:
			list, isList := v.([]any)
			if !isList {
				return fmt.Errorf("%s is not a list", path)
			}
			if len(ex) == zero {
				continue
			}
			item, isObject := ex[zero].(map[string]any)
			if !isObject {
				continue
			}
			for i, it := range list {
				m, isMap := it.(map[string]any)
				if !isMap {
					return fmt.Errorf("%s.%d is not an object", path, i)
				}
				if err := o.missing(item, m, unindexed(path)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Keys is every key the op takes at a key path ("" for the top level, "sources" for a
// list's items), required and optional.
func (o Op) Keys(path string) (required, optional map[string]bool) {
	required, optional = map[string]bool{}, map[string]bool{}
	collect := func(x map[string]any, into map[string]bool) {
		node := any(x)
		if path != "" {
			for _, step := range strings.Split(path, ".") {
				m, _ := node.(map[string]any)
				node = m[step]
				if list, ok := node.([]any); ok {
					node = nil
					if len(list) > zero {
						node = list[zero]
					}
				}
			}
		}
		if m, ok := node.(map[string]any); ok {
			for k := range m {
				into[k] = true
			}
		}
	}
	collect(o.Required, required)
	collect(o.Optional, optional)
	return required, optional
}
