package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestSQLPreviewUsesLiveQueryBuilder(t *testing.T) {
	handler := (&app{}).routes()
	for _, mode := range searchModes {
		params := url.Values{"q": {"usb hub"}, "mode": {mode}, "category": {"Electronics"}, "limit": {"5"}}
		p, err := parseSearch(params)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := searchSQL(p, "[1,2,3]")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/search/sql?"+params.Encode(), nil))
		var response map[string]string
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != 200 || response["sql_template"] != want || response["mode"] != mode {
			t.Fatalf("%s: unexpected preview status or SQL: %d %v", mode, recorder.Code, response)
		}
	}
}
