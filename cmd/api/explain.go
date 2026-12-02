package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/jackc/pgx/v5"
)

type explainNode struct {
	Type          string        `json:"Node Type"`
	Relation      string        `json:"Relation Name,omitempty"`
	Index         string        `json:"Index Name,omitempty"`
	Subplan       string        `json:"Subplan Name,omitempty"`
	Estimate      int64         `json:"Plan Rows"`
	Rows          *float64      `json:"Actual Rows,omitempty"`
	Loops         *float64      `json:"Actual Loops,omitempty"`
	RowsDiscarded *float64      `json:"Rows Removed by Filter,omitempty"`
	Hits          *int64        `json:"Shared Hit Blocks,omitempty"`
	Reads         *int64        `json:"Shared Read Blocks,omitempty"`
	TempRead      *int64        `json:"Temp Read Blocks,omitempty"`
	TempWritten   *int64        `json:"Temp Written Blocks,omitempty"`
	Children      []explainNode `json:"Plans,omitempty"`
}

type explainDocument struct {
	Plan     explainNode `json:"Plan"`
	Planning *float64    `json:"Planning Time,omitempty"`
	Run      *float64    `json:"Execution Time,omitempty"`
}

// searchSQLPreview uses the same query builder as the live search.
func searchSQLPreview(w http.ResponseWriter, r *http.Request) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_query", "invalid query encoding")
		return
	}
	p, err := parseSearch(values)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	statement, _ := searchSQL(p, "")
	writeJSON(w, http.StatusOK, map[string]string{"mode": p.Mode, "sql_template": statement})
}

func (a *app) explain(w http.ResponseWriter, r *http.Request) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_query", "invalid query encoding")
		return
	}
	analyze := false
	if flags, present := values["analyze"]; present {
		if len(flags) != 1 || (flags[0] != "0" && flags[0] != "1") {
			writeError(w, http.StatusBadRequest, "invalid_query", "analyze must be 0 or 1")
			return
		}
		analyze = flags[0] == "1"
		values.Del("analyze")
	}
	p, err := parseSearch(values)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	if !acquire(a.diagnostics) {
		busy(w)
		return
	}
	defer func() { <-a.diagnostics }()
	if !acquire(a.slots) {
		busy(w)
		return
	}
	defer func() { <-a.slots }()
	timeout := a.timeout
	if p.Mode == "exact" {
		if !acquire(a.exact) {
			busy(w)
			return
		}
		defer func() { <-a.exact }()
		timeout = a.exactTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	version, err := catalogVersion(ctx, a.db)
	if err != nil {
		handleError(w, err)
		return
	}
	var vector string
	if p.Mode != "lexical" {
		vector, _, err = a.searchVector(ctx, p.Query, version)
		if err != nil {
			handleError(w, err)
			return
		}
	}
	statement, args := searchSQL(p, vector)
	prefix := "EXPLAIN (FORMAT JSON) "
	if analyze {
		prefix = "EXPLAIN (FORMAT JSON, ANALYZE, BUFFERS, TIMING OFF) "
	}
	var plans []explainDocument
	err = a.searchTransaction(ctx, p, func(tx pgx.Tx) error {
		var encoded []byte
		if err := tx.QueryRow(ctx, prefix+statement, args...).Scan(&encoded); err != nil {
			return err
		}
		return json.Unmarshal(encoded, &plans)
	})
	if err == nil && (len(plans) != 1 || plans[0].Plan.Type == "") {
		err = errors.New("unexpected PostgreSQL plan response")
	}
	if err != nil {
		handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Mode     string          `json:"mode"`
		Analyzed bool            `json:"analyzed"`
		SQL      string          `json:"sql_template"`
		Explain  explainDocument `json:"explain"`
	}{p.Mode, analyze, statement, plans[0]})
}
