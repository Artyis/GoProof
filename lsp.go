package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"

	"golang.org/x/tools/go/packages"
)

type location struct {
	path                          string
	line, endLine, offset, column int
	name                          string
}

func locate(p *packages.Package, f *ast.FuncDecl) *location {
	start := p.Fset.PositionFor(f.Name.Pos(), false)
	end := p.Fset.PositionFor(f.End(), false)
	return &location{start.Filename, start.Line - 1, end.Line - 1, start.Offset, start.Column - 1, f.Name.Name}
}
func position(line, col int) object { return object{"line": line, "character": col} }
func (l *location) span(src []byte) object {
	line, start, end := 0, 0, 0
	if l != nil && l.offset <= len(src) && l.offset >= l.column {
		line = l.line
		start = len(utf16.Encode([]rune(string(src[l.offset-l.column : l.offset]))))
		end = start + len(utf16.Encode([]rune(l.name)))
	}
	return object{"start": position(line, start), "end": position(line, end)}
}
func detail(r result) string {
	text := strings.TrimSpace(r.Status + " " + r.Function + " " + r.Reason)
	if len(r.Inputs) > 0 {
		text += fmt.Sprint(" ", r.Inputs)
	}
	if len(r.Trace) > 0 {
		text += "\n" + strings.Join(r.Trace, " → ")
	}
	return text
}

type documentParams struct {
	TextDocument   struct{ URI, Text string }
	ContentChanges []struct{ Text string }
	Position       struct{ Line int }
}

func (s *server) hover(raw json.RawMessage) any {
	var d documentParams
	if json.Unmarshal(raw, &d) != nil {
		return nil
	}
	for _, r := range s.last {
		l := r.location
		if l != nil && s.documents[l.path] == d.TextDocument.URI && l.line <= d.Position.Line && l.endLine >= d.Position.Line {
			return object{"contents": object{"kind": "plaintext", "value": detail(r)}}
		}
	}
	return nil
}
func (s *server) publish(uri string, diags []object) error {
	return s.send(object{"method": "textDocument/publishDiagnostics", "params": object{"uri": uri, "diagnostics": diags}})
}
func uriPath(path string, windows bool) string {
	if windows && len(path) >= 4 && path[0] == '/' && path[2] == ':' && path[3] == '/' &&
		(path[1] >= 'a' && path[1] <= 'z' || path[1] >= 'A' && path[1] <= 'Z') {
		return path[1:]
	}
	return path
}
func (s *server) notify(req request) error {
	var d documentParams
	if json.Unmarshal(req.Params, &d) != nil {
		return nil
	}
	uri := d.TextDocument.URI
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Host != "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, filepath.FromSlash(uriPath(u.Path, runtime.GOOS == "windows")))
	if err != nil {
		return nil
	}
	path, err := localFile(rel)
	if err != nil {
		return nil
	}
	switch req.Method {
	case "textDocument/didOpen":
		s.documents[path] = uri
		s.overlay[path] = []byte(d.TextDocument.Text)
	case "textDocument/didChange":
		if len(d.ContentChanges) == 0 || s.documents[path] != uri {
			return nil
		}
		s.overlay[path] = []byte(d.ContentChanges[len(d.ContentChanges)-1].Text)
	case "textDocument/didSave":
		if s.documents[path] != uri {
			return nil
		}
	case "textDocument/didClose":
		delete(s.documents, path)
		delete(s.overlay, path)
		if err = s.publish(uri, []object{}); err != nil {
			return err
		}
	default:
		return nil
	}
	s.last = nil
	if len(s.documents) == 0 {
		return nil
	}
	o := s.options
	o.mode = "verify"
	s.last = o.scan(s.patterns)
	for path, uri := range s.documents {
		diagnostics := []object{}
		for _, r := range s.last {
			if r.Status == "VERIFIED" || r.Reason == "no matching functions or contracts" || r.location != nil && r.location.path != path {
				continue
			}
			severity := 1
			if r.Status == "UNKNOWN" {
				severity = 2
			}
			diagnostics = append(diagnostics, object{"range": r.location.span(s.overlay[path]), "severity": severity, "source": "goproof", "code": r.Status, "message": detail(r)})
		}
		if err = s.publish(uri, diagnostics); err != nil {
			return err
		}
	}
	return nil
}
