package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalDatabaseRequiresLoopbackAndSameOrigin(t *testing.T) {
	const password = "only-present-for-authorized-local-request"
	app := &app{databaseConnection: &localDBConnection{
		Host: "127.0.0.1", Port: 55432, Database: "catalog", User: "catalog_reader", Password: password,
	}}
	for _, tc := range []struct {
		name, host, origin, marker string
		want                       int
	}{
		{"same origin", "127.0.0.1:8080", "http://127.0.0.1:8080", "1", 200},
		{"localhost", "localhost:8081", "http://localhost:8081", "1", 200},
		{"other local port", "127.0.0.1:8080", "http://127.0.0.1:8081", "1", 403},
		{"external host", "example.test", "http://example.test", "1", 403},
		{"no origin", "127.0.0.1:8080", "", "1", 403},
		{"no marker", "127.0.0.1:8080", "http://127.0.0.1:8080", "", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/v1/lab/database", nil)
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("X-CatalogLab-Local", tc.marker)
			recorder := httptest.NewRecorder()
			app.routes().ServeHTTP(recorder, r)
			if recorder.Code != tc.want || strings.Contains(recorder.Body.String(), password) != (tc.want == 200) {
				t.Fatalf("unexpected credential response status %d", recorder.Code)
			}
			if tc.want == 200 && recorder.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("credential response can be cached")
			}
		})
	}
	app.databaseConnection = nil
	recorder := httptest.NewRecorder()
	app.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/v1/lab/database", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("disabled endpoint returned status %d", recorder.Code)
	}
}
