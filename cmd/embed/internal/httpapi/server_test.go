package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddingEndpoints(t *testing.T) {
	server := Handler(func(string) ([]float32, error) { return make([]float32, 384), nil }, 1)
	for _, tc := range []struct {
		path      string
		n, status int
	}{{"/embed", 256, 200}, {"/embed", 257, 400}, {"/embed/document", 900, 200}, {"/embed/document", 1025, 400}} {
		r := httptest.NewRequest("POST", tc.path, strings.NewReader(`{"text":"`+strings.Repeat("a", tc.n)+`"}`))
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		if w.Code != tc.status || w.Code == 200 && !strings.Contains(w.Body.String(), version) {
			t.Fatal(tc, w.Code)
		}
	}
}
