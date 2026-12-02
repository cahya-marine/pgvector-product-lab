package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTraceStreamsRealFailure(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://localhost/catalog")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	a := &app{
		db: pool, timeout: time.Second, diagnostics: make(chan struct{}, 1),
		slots: make(chan struct{}, 1), metrics: newSearchMetrics(),
	}
	recorder := httptest.NewRecorder()
	a.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/search/trace?q=usb+hub&mode=lexical", nil))
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "application/x-ndjson" || !recorder.Flushed {
		t.Fatalf("unexpected trace response: %d %v", recorder.Code, recorder.Header())
	}
	lines := strings.Split(strings.TrimSpace(recorder.Body.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected events: %s", recorder.Body.String())
	}
	var start, failed traceEvent
	if err := json.Unmarshal([]byte(lines[0]), &start); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &failed); err != nil {
		t.Fatal(err)
	}
	if start.Stage != "api" || start.State != "started" || start.Data.(map[string]any)["query"] != "usb hub" ||
		failed.Stage != "api" || failed.State != "failed" ||
		failed.Data.(map[string]any)["code"] != "database_unavailable" || failed.ElapsedMS < start.ElapsedMS {
		t.Fatalf("unexpected trace events: %+v %+v", start, failed)
	}
	if len(a.slots) != 0 || len(a.diagnostics) != 0 || a.metrics.snapshot()["lexical"].Requests != 0 {
		t.Fatal("trace retained capacity or counted as a regular search")
	}
}

func TestTraceRejectsInvalidAndOverloadedRequests(t *testing.T) {
	a := &app{diagnostics: make(chan struct{}, 1)}
	a.diagnostics <- struct{}{}
	for query, want := range map[string]int{"q=%ZZ": 400, "q=mouse&mode=bad": 400, "q=mouse&mode=ann": 503} {
		recorder := httptest.NewRecorder()
		a.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/search/trace?"+query, nil))
		if recorder.Code != want {
			t.Errorf("%s: got %d, want %d", query, recorder.Code, want)
		}
	}
}
