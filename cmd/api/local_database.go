package main

import (
	"net"
	"net/http"
	"strings"
)

type localDBConnection struct {
	Host     string `json:"host"`
	Port     uint16 `json:"port"`
	Database string `json:"database"`
	User     string `json:"user"`
	Password string `json:"password"`
}

func (a *app) showLocalDatabase(w http.ResponseWriter, r *http.Request) {
	if a.databaseConnection == nil {
		writeError(w, http.StatusNotFound, "disabled", "local database details are disabled")
		return
	}
	host := r.Host
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "[::1]", "::1":
	default:
		writeError(w, http.StatusForbidden, "local_only", "open CatalogLab on localhost")
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if r.Header.Get("Origin") != scheme+"://"+r.Host || r.Header.Get("X-CatalogLab-Local") != "1" {
		writeError(w, http.StatusForbidden, "same_origin_only", "database details require a local same-origin request")
		return
	}
	writeJSON(w, http.StatusOK, a.databaseConnection)
}
