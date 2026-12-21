package main

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// Only show locations in the selected source. Never open a path taken
// from a diagnostic (for example one supplied by a //line directive).
func (f finding) site() (int, int, string) {
	if m := sitePrefix.FindStringSubmatch(f.Reason); m != nil {
		if f.location != nil && filepath.Clean(m[1]) == filepath.Clean(f.location.path) {
			line, _ := strconv.Atoi(m[2])
			col, _ := strconv.Atoi(m[3])
			if line > 0 && col > 0 {
				return line, col, m[4]
			}
		}
		return f.Line, 0, filepath.Base(m[1]) + ":" + m[2] + ":" + m[3] + " " + m[4]
	}
	return f.Line, 0, f.Reason
}

func terminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok {
		return false
	}
	stat, err := file.Stat()
	return err == nil && stat.Mode()&os.ModeCharDevice != 0 && os.Getenv("TERM") != "dumb"
}

func (f finding) excerpt(w io.Writer) {
	line, col, _ := f.site()
	if col == 0 || f.location == nil {
		return
	}
	data, err := os.ReadFile(f.location.path)
	if err != nil {
		return
	}
	lines := strings.Split(string(data), "\n")
	if line > len(lines) {
		return
	}
	src := strings.TrimSuffix(lines[line-1], "\r")
	if len(src) > 240 || col > len(src) || strings.ContainsFunc(src, func(r rune) bool { return unicode.IsControl(r) && r != '\t' }) {
		return
	}
	expand := func(s string) string { return strings.ReplaceAll(s, "\t", "    ") }
	prefix := fmt.Sprintf("%5d | ", line)
	fmt.Fprintln(w, prefix+expand(src))
	marker := "^"
	if terminal(w) && os.Getenv("NO_COLOR") == "" {
		marker = "\x1b[1;31m^\x1b[0m"
	}
	fmt.Fprintf(w, "%*s%s\n", len([]rune(prefix+expand(src[:col-1]))), "", marker)
}

func (s scanReport) sarif() object {
	results := []object{}
	for _, f := range s.Results {
		if f.Status == "VERIFIED" || f.Baseline == "known" {
			continue
		}
		line, _, reason := f.site()
		level := "warning"
		if f.Status == "FAILED" {
			level = "error"
		}
		if reason == "" {
			reason = "No complete proof"
		}
		item := object{"ruleId": "GoProof/" + f.Status, "level": level, "message": object{"text": f.Function + ": " + reason}}
		if line > 0 && f.File != "" && filepath.IsLocal(f.File) {
			// Go positions are byte offsets. Omit columns instead of publishing them as UTF-16.
			uri := (&url.URL{Path: f.File}).EscapedPath()
			item["locations"] = []object{{"physicalLocation": object{"artifactLocation": object{"uri": uri}, "region": object{"startLine": line}}}}
		}
		results = append(results, item)
	}
	driver := object{"name": "GoProof", "version": version, "informationUri": "https://github.com/Artyis/GoProof"}
	return object{"version": "2.1.0", "$schema": "https://json.schemastore.org/sarif-2.1.0.json", "runs": []object{{"tool": object{"driver": driver}, "results": results}}}
}
