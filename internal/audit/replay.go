package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Generate ordinary failing regression tests. Overlay paths keep them out of
// the target tree. Only failures with our explicit marker confirm a witness.
func (r *Report) Generate(dir string, replay bool, timeout time.Duration) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// Do not overwrite an existing suite or follow pre-existing test symlinks.
	if entries, err := os.ReadDir(dir); err != nil {
		return err
	} else if len(entries) > 0 {
		dir, err = os.MkdirTemp(dir, "run-")
		if err != nil {
			return err
		}
	}
	for i := range r.Findings {
		f := &r.Findings[i]
		if f.body == "" {
			continue
		}
		name := fmt.Sprintf("TestGoProofAuto%d", i)
		code, err := f.testSource(name)
		if err != nil {
			f.Status = "UNKNOWN"
			f.Evidence = append(f.Evidence, err.Error())
			continue
		}
		path := filepath.Join(dir, name+".go.txt")
		if err = os.WriteFile(path, code, 0600); err != nil {
			return err
		}
		f.Test = path

		original := filepath.Join(filepath.Dir(f.pkg.CompiledGoFiles[0]), fmt.Sprintf("goproof_auto_%d_test.go", i))
		if _, err := os.Lstat(original); !os.IsNotExist(err) {
			return fmt.Errorf("overlay path occupied: %s", original)
		}
		manifest := filepath.Join(dir, name+".overlay.json")
		b, err := json.Marshal(map[string]any{"Replace": map[string]string{original: path}})
		if err != nil {
			return err
		}
		if err = os.WriteFile(manifest, b, 0600); err != nil {
			return err
		}
		if replay {
			f.run(name, manifest, timeout)
		}
	}
	return nil
}
func (f *Finding) run(name, overlay string, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-json", "-count=1", "-vet=off", "-overlay="+overlay, "-run=^"+name+"$", f.pkg.PkgPath)
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		f.Status = "TIMEOUT"
		return
	}
	var failed, passed bool
	for _, line := range bytes.Split(output, []byte("\n")) {
		var ev struct{ Test, Action, Output string }
		if json.Unmarshal(line, &ev) != nil || ev.Test != name {
			continue
		}
		switch ev.Action {
		case "fail":
			failed = true
		case "pass":
			passed = true
		case "output":
			if _, msg, ok := strings.Cut(ev.Output, "GOPROOF_WITNESS "); ok {
				f.Witness = strings.TrimSpace(msg)
			}
		}
	}
	switch {
	case err != nil && failed && f.Witness != "":
		f.Status = "CONFIRMED"
		if f.Scope == "slice" {
			f.Status = "CONFIRMED_SLICE"
		}
	case err == nil && passed:
		if f.Status == "FAILED" {
			f.Status = "UNKNOWN"
			f.Evidence = append(f.Evidence, "solver and runtime disagree")
		} else {
			f.Status = "NOT_REPRODUCED"
		}
	default:
		f.Status = "UNKNOWN"
		if len(output) > 1300 {
			output = output[:1300]
		}
		f.Evidence = append(f.Evidence, string(output))
	}
}

func (f Finding) testSource(name string) ([]byte, error) {
	src := fmt.Sprintf("package %s\nimport (\n\"testing\"\n%s\n)\nfunc %s(t *testing.T){\n%s\n}\n", f.pkg.Name, f.imports, name, f.body)
	return format.Source([]byte(src))
}

// TestSources renders the same regressions as Generate without writing or running them.
func (r Report) TestSources() (map[string]string, error) {
	tests := map[string]string{}
	for i, f := range r.Findings {
		if f.body == "" {
			continue
		}
		name := fmt.Sprintf("TestGoProofAuto%d", i)
		code, err := f.testSource(name)
		if err != nil {
			return nil, err
		}
		tests[fmt.Sprintf("%s/%s_test.go", f.pkg.PkgPath, name)] = string(code)
	}
	return tests, nil
}
