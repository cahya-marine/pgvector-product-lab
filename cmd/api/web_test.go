package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebAssets(t *testing.T) {
	handler := (&app{}).routes()
	for path, mime := range map[string]string{
		"/docs":                        "text/html",
		"/openapi.json":                "application/json",
		"/assets/swagger-init.js":      "application/javascript",
		"/assets/swagger-ui-bundle.js": "application/javascript",
		"/assets/swagger-ui.css":       "text/css",
		"/search":                      "text/html",
		"/assets/procurement.js":       "application/javascript",
		"/":                            "text/html",
		"/architecture":                "text/html",
		"/assets/architecture.js":      "application/javascript",
		"/assets/architecture.css":     "text/css",
		"/assets/app.css":              "text/css",
		"/ranking":                     "text/html",
		"/assets/ranking.css":          "text/css",
		"/assets/vector-guide.js":      "application/javascript",
		"/assets/ranking.js":           "application/javascript",
		"/assets/app.js":               "application/javascript",
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK || !strings.HasPrefix(recorder.Header().Get("Content-Type"), mime) ||
			recorder.Header().Get("Content-Security-Policy") == "" || recorder.Body.Len() == 0 {
			t.Fatalf("invalid asset response for %s: %d, %v", path, recorder.Code, recorder.Header())
		}
		cached := httptest.NewRequest(http.MethodGet, path, nil)
		cached.Header.Set("If-None-Match", recorder.Header().Get("ETag"))
		recorder = httptest.NewRecorder()
		handler.ServeHTTP(recorder, cached)
		if recorder.Code != http.StatusNotModified || recorder.Body.Len() != 0 {
			t.Errorf("asset did not revalidate: %s", path)
		}
	}
	for _, path := range []string{"/missing", "/assets/index.html", "/assets/ranking.html", "/assets/architecture.html", "/v1/missing"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusNotFound {
			t.Errorf("unexpected HTTP %d for %s", recorder.Code, path)
		}
	}
}

func TestMetricsWindowAndOutcomes(t *testing.T) {
	metrics := newSearchMetrics()
	for n := 1; n <= 300; n++ {
		entry := metrics.start("ann")
		metrics.finish(entry, http.StatusOK, false, searchTiming{Total: float64(n), DB: 2, Embedding: 1})
	}
	app := &app{metrics: metrics, slots: make(chan struct{}, 1)}
	app.slots <- struct{}{}
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/search?q=hub&mode=ann", nil))
	canceled := metrics.start("ann")
	metrics.finish(canceled, 499, false, searchTiming{})
	metrics.start("ann")
	snapshot := metrics.snapshot()["ann"]
	if snapshot.Requests != 302 || snapshot.Succeeded != 300 || snapshot.Failed != 1 ||
		snapshot.Busy != 1 || snapshot.Canceled != 1 || snapshot.InFlight != 1 || snapshot.Samples != sampleWindow {
		t.Fatalf("unexpected outcomes: %+v", snapshot)
	}
	if snapshot.Total.P50 != 172 || snapshot.Total.P95 != 288 || snapshot.Total.P99 != 298 ||
		snapshot.DB.P95 != 2 || snapshot.Embedding.P95 != 1 {
		t.Fatalf("unexpected window percentiles: %+v, %+v, %+v", snapshot.Total, snapshot.DB, snapshot.Embedding)
	}
	entry := metrics.start("lexical")
	metrics.finish(entry, http.StatusOK, false, searchTiming{Total: 2, DB: 1})
	if lexical := metrics.snapshot()["lexical"]; lexical.Embedding != nil || lexical.DB.P95 != 1 {
		t.Fatalf("unexpected lexical embedding metric: %+v", lexical)
	}
}
