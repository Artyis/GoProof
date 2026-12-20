// Package http26 contains regression fixtures, including intentional errors.
package http26

import (
	"net/http"
	"strconv"
	"strings"
)

type Catalog struct{ Limit int }

func (c *Catalog) Page(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		http.Error(w, "use GET", 405)
		return
	}
	page, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || page <= 0 || page > c.Limit {
		http.Error(w, "invalid page", 400)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func Export(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Query().Get("format"), "csv") {
		http.Error(w, "unsupported format", 400)
	}
	w.WriteHeader(http.StatusOK)
}

func Status(w http.ResponseWriter, r *http.Request) {
	code, err := strconv.Atoi(r.URL.Query().Get("code"))
	if err != nil {
		http.Error(w, "invalid code", 400)
		return
	}
	w.WriteHeader(code)
}
