package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type object = map[string]any
type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}
type server struct {
	options
	patterns  []string
	output    io.Writer
	documents map[string]string
	last      []result
}

const maxMessage = 8 << 20

func (s *server) send(msg object) error {
	msg["jsonrpc"] = "2.0"
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if s.mode == "lsp" {
		if _, err = fmt.Fprintf(s.output, "Content-Length: %d\r\n\r\n", len(b)); err != nil {
			return err
		}
	} else {
		b = append(b, '\n')
	}
	_, err = s.output.Write(b)
	return err
}
func packet(r *bufio.Reader, lsp bool) ([]byte, error) {
	size := -1
	total := 0
	for {
		line, prefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		total += len(line) + 1
		if total > maxMessage {
			return nil, fmt.Errorf("message too large")
		}
		if !lsp {
			data := bytes.Clone(line)
			for prefix {
				line, prefix, err = r.ReadLine()
				if err != nil {
					return nil, err
				}
				if len(data)+len(line) > maxMessage {
					return nil, fmt.Errorf("message too large")
				}
				data = append(data, line...)
			}
			return data, nil
		}
		if prefix {
			return nil, fmt.Errorf("header too long")
		}
		if len(line) == 0 {
			break
		}
		k, v, _ := strings.Cut(string(line), ":")
		if strings.EqualFold(k, "Content-Length") {
			size, err = strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, err
			}
		}
	}
	if size < 0 || size > maxMessage {
		return nil, fmt.Errorf("invalid content length")
	}
	b := make([]byte, size)
	_, err := io.ReadFull(r, b)
	return b, err
}
func serve(o options, patterns []string, in io.Reader, out io.Writer) error {
	s := server{options: o, patterns: patterns, output: out, documents: map[string]string{}}
	s.overlay = map[string][]byte{}
	r := bufio.NewReader(in)
	initialized, shutdown := false, false
	for {
		b, err := packet(r, o.mode == "lsp")
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		var req request
		if json.Unmarshal(b, &req) != nil {
			if err = s.send(object{"id": nil, "error": object{"code": -32700, "message": "parse error"}}); err != nil {
				return err
			}
			continue
		}
		if req.Method == "exit" && o.mode == "lsp" {
			return nil
		}
		resp := object{"id": req.ID}
		fail := func(code int, msg string) { resp["error"] = object{"code": code, "message": msg} }
		switch {
		case shutdown:
			fail(-32600, "server shut down")
		case req.Method == "initialize" && !initialized:
			initialized = true
			if o.mode == "lsp" {
				resp["result"] = object{"capabilities": object{"textDocumentSync": object{"openClose": true, "change": 1, "save": true}, "hoverProvider": true}}
			} else {
				var v struct{ ProtocolVersion string }
				if len(req.Params) > 0 && json.Unmarshal(req.Params, &v) != nil {
					initialized = false
					fail(-32602, "invalid initialization parameters")
					break
				}
				switch v.ProtocolVersion {
				case "2025-03-26", "2025-06-18", "2024-11-05":
				default:
					v.ProtocolVersion = "2025-11-25"
				}
				resp["result"] = object{"protocolVersion": v.ProtocolVersion, "serverInfo": object{"name": "goproof", "version": version}, "capabilities": object{"tools": object{}}}
			}
		case !initialized:
			fail(-32002, "initialize first")
		case o.mode == "lsp" && req.Method == "shutdown":
			shutdown = true
			resp["result"] = nil
		case o.mode == "lsp" && req.Method == "textDocument/hover":
			resp["result"] = s.hover(req.Params)
		case o.mode == "lsp" && req.ID == nil:
			if err = s.notify(req); err != nil {
				return err
			}
		case o.mode == "mcp" && req.Method == "ping":
			resp["result"] = object{}
		case o.mode == "mcp" && req.Method == "tools/list":
			resp["result"] = object{"tools": toolList()}
		case o.mode == "mcp" && req.Method == "tools/call":
			value, err := s.call(req.Params)
			if err != nil {
				fail(-32602, err.Error())
			} else {
				resp["result"] = value
			}
		default:
			fail(-32601, "method not found")
		}
		if req.ID != nil {
			if err = s.send(resp); err != nil {
				return err
			}
		}
	}
}
