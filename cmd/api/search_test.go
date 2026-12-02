package main

import (
	"math"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSearchValidation(t *testing.T) {
	for _, raw := range []string{
		"", "q=%FF", "q=%00", "q=a&q=b", "q=a&mode=invalid",
		"q=a&limit=0", "q=a&limit=20&candidates=10", "q=a&min_price=NaN",
		"q=a&min_price=3&max_price=2", "q=a&max_price=1e3", "q=a&ef_search=1001",
		"q=a&category=%27Electronics", "q=a&unknown=1",
	} {
		query, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseSearch(query); err == nil {
			t.Errorf("accepted invalid query %q", raw)
		}
	}
}

func TestSearchModesAndBoundFilters(t *testing.T) {
	for _, mode := range []string{"ann", "exact", "lexical", "hybrid"} {
		values := url.Values{
			"mode": {mode}, "category": {"Electronics"},
			"min_price": {"12.50"}, "max_price": {"50"}, "q": {"headphone' --"},
		}
		params, err := parseSearch(values)
		if err != nil {
			t.Fatal(err)
		}
		query, args := searchSQL(params, "[1,2]")
		if strings.Contains(query, "headphone") || strings.Contains(query, "Electronics") ||
			!strings.Contains(query, "p.category = $1") || !strings.Contains(query, "p.price <= $3") ||
			args[0] != "Electronics" || args[1] != 12.5 || args[2] != float64(50) {
			t.Errorf("invalid parameter binding for %s: %s %#v", mode, query, args)
		}
		if (mode == "ann" || mode == "hybrid") != strings.Contains(query, "halfvec(384)") {
			t.Errorf("unexpected use of half-precision index in %s", mode)
		}
		if (mode == "lexical" || mode == "hybrid") != strings.Contains(query, "websearch_to_tsquery") {
			t.Errorf("unexpected use of text search in %s", mode)
		}
	}
}

func TestVectorLiteral(t *testing.T) {
	values := make([]float32, 384)
	if _, err := vectorLiteral(values); err == nil {
		t.Fatal("zero vector accepted")
	}
	values[0] = float32(math.Inf(1))
	if _, err := vectorLiteral(values); err == nil {
		t.Fatal("infinite value accepted")
	}
	values[0] = 0.125
	literal, err := vectorLiteral(values)
	if err != nil || !strings.HasPrefix(literal, "[0.125,0,") || strings.Count(literal, ",") != 383 {
		t.Fatalf("invalid literal: %q (%v)", literal, err)
	}
}

func TestHTTPValidationAndBackpressure(t *testing.T) {
	a := &app{slots: make(chan struct{}, 1)}
	handler := a.routes()
	for path, status := range map[string]int{
		"/healthz": 200, "/v1/search?q=%ZZ": 400, "/v1/products/short": 400,
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest("GET", path, nil))
		if recorder.Code != status {
			t.Errorf("%s: got HTTP %d, want %d", path, recorder.Code, status)
		}
	}
	a.slots <- struct{}{}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", "/v1/search?q=lamp", nil))
	if recorder.Code != 503 || recorder.Header().Get("Retry-After") != "1" {
		t.Fatalf("unexpected overload response: %d, %v", recorder.Code, recorder.Header())
	}
}
