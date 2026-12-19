// Package bootstrap is the one place the module reads its process environment, as the
// core's settings source check requires (no environment read outside internal/bootstrap).
package bootstrap

import "os"

// ChildEnv is the environment a child process starts with: this process's own
// environment plus extra, which wins on a repeated name.
func ChildEnv(extra map[string]string) []string {
	out := make([]string, 0, len(extra))
	for _, kv := range os.Environ() {
		name := kv
		for i := range len(kv) {
			if kv[i] == '=' {
				name = kv[:i]
				break
			}
		}
		if _, ok := extra[name]; ok {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range extra {
		out = append(out, k+"="+v)
	}
	return out
}

// PayloadDirEnv is RAIO_SERVERD_PAYLOAD_DIR, which the module image sets to where it put
// the engine payload (docs/contracts/serverd.md); empty when unset.
func PayloadDirEnv() string { return os.Getenv("RAIO_SERVERD_PAYLOAD_DIR") }
