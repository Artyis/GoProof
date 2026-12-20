package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// Cache the solver boundary, after inlining, type analysis, loop induction
// and schedule exploration. No source dependency can bypass VC generation.
type cache struct{ dir, identity string }

func newCache(dir, solver string) (*cache, error) {
	bin, err := exec.LookPath(solver)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	for _, path := range []string{self, bin} {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(h, f)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, err
		}
	}
	return &cache{dir, fmt.Sprintf("%x", h.Sum(nil))}, nil
}

func (v *engine) cachePath(c *cache, name string) string {
	h := sha256.New()
	enc := keyEncoder{encoder: json.NewEncoder(h)}
	enc.add([]string{c.identity, name, v.script.String()})
	for _, q := range v.checks {
		enc.add([]any{q.condition, q.reason, q.uncertain})
	}
	ids := map[string]string{}
	for k, x := range v.witnesses {
		ids[k] = x.term
	}
	enc.add(ids)
	enc.add(v.traces)
	enc.add(v.reused)
	for _, r := range v.reads {
		enc.add([]string{r.name, r.index, r.visible, r.initial})
	}
	if enc.err != nil {
		return ""
	}
	return filepath.Join(c.dir, fmt.Sprintf("%x.json", h.Sum(nil)))
}

type record struct {
	Result   result
	Checksum string
}

func checksum(path string, r result) string {
	b, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	return digest(append([]byte(filepath.Base(path)), b...))
}
func cached(path, name string) (result, bool) {
	var entry record
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &entry) != nil {
		return result{}, false
	}
	r := entry.Result
	if entry.Checksum == "" || r.Function != name || (r.Status != "VERIFIED" && r.Status != "FAILED") || entry.Checksum != checksum(path, r) {
		return result{}, false
	}
	r.Cached = true
	return r, true
}

// Never use a partial serialization as a cache key.
type keyEncoder struct {
	encoder *json.Encoder
	err     error
}

func (k *keyEncoder) add(data any) {
	if k.err == nil {
		k.err = k.encoder.Encode(data)
	}
}
