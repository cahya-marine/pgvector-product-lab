package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

type searchResult struct {
	Mode      string       `json:"mode"`
	Items     []item       `json:"items"`
	TimingMS  searchTiming `json:"timing_ms"`
	statement string
	args      []any
}

type traceEvent struct {
	Stage     string  `json:"stage"`
	State     string  `json:"state"`
	ElapsedMS float64 `json:"elapsed_ms"`
	Data      any     `json:"data,omitempty"`
}

func (a *app) runSearch(ctx context.Context, p searchParams, observe func(traceEvent) error) (searchResult, error) {
	start := time.Now()
	result := searchResult{Mode: p.Mode}
	emit := func(stage, state string, data any) error {
		if observe == nil {
			return nil
		}
		return observe(traceEvent{Stage: stage, State: state, ElapsedMS: millis(time.Since(start)), Data: data})
	}

	if observe != nil {
		params := map[string]any{"query": p.Query, "mode": p.Mode, "limit": p.Limit}
		if p.Category != "" {
			params["category"] = p.Category
		}
		if p.MinPrice != nil {
			params["min_price"] = *p.MinPrice
		}
		if p.MaxPrice != nil {
			params["max_price"] = *p.MaxPrice
		}
		if p.Mode == "ann" || p.Mode == "hybrid" {
			params["candidates"], params["ef_search"] = p.Candidates, p.EF
		}
		if err := emit("api", "started", params); err != nil {
			return result, err
		}
	}
	version, err := catalogVersion(ctx, a.db)
	if err != nil {
		return result, err
	}
	if err := emit("api", "completed", nil); err != nil {
		return result, err
	}

	var vector string
	if p.Mode == "lexical" {
		if err := emit("embed", "skipped", nil); err != nil {
			return result, err
		}
	} else {
		if err := emit("embed", "started", nil); err != nil {
			return result, err
		}
		embedStart := time.Now()
		var embedding embeddingResponse
		vector, embedding, err = a.searchVector(ctx, p.Query, version)
		if err != nil {
			return result, err
		}
		result.TimingMS.Embedding = millis(time.Since(embedStart))
		if observe != nil {
			data := map[string]any{
				"model_version": embedding.Version, "dimensions": len(embedding.Vector),
				"first_values": embedding.Vector[:8], "duration_ms": result.TimingMS.Embedding,
			}
			if err := emit("embed", "completed", data); err != nil {
				return result, err
			}
		}
	}

	statement, args := searchSQL(p, vector)
	if observe != nil {
		if err := emit("retrieve", "started", map[string]string{"sql_template": statement}); err != nil {
			return result, err
		}
	}
	dbStart := time.Now()
	result.Items, err = a.search(ctx, p, statement, args)
	if err != nil {
		return result, err
	}
	result.TimingMS.DB = millis(time.Since(dbStart))
	result.statement, result.args = statement, args
	result.TimingMS.Total = millis(time.Since(start))
	if observe != nil {
		if err := emit("retrieve", "completed", map[string]any{
			"returned": len(result.Items), "duration_ms": result.TimingMS.DB,
		}); err != nil {
			return result, err
		}
		// PostgreSQL has already calculated the ranking inside the statement.
		err = emit("rank", "completed", result)
	}
	return result, err
}

func (a *app) traceSearch(w http.ResponseWriter, r *http.Request) {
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
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "stream_unavailable", "streaming is unavailable")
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
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Accel-Buffering", "no")
	encoder := json.NewEncoder(w)
	started, stage := time.Now(), "api"
	var writeErr error
	_, err = a.runSearch(ctx, p, func(event traceEvent) error {
		stage = event.Stage
		writeErr = encoder.Encode(event)
		if writeErr == nil {
			flusher.Flush()
		}
		return writeErr
	})
	if err == nil || writeErr != nil || r.Context().Err() != nil {
		return
	}
	_, code, message := searchError(err)
	_ = encoder.Encode(traceEvent{
		Stage: stage, State: "failed", ElapsedMS: millis(time.Since(started)),
		Data: map[string]string{"code": code, "message": message},
	})
	flusher.Flush()
}
