package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExplainValidationAndAdmission(t *testing.T) {
	a := &app{metrics: newSearchMetrics(), diagnostics: make(chan struct{}, 1)}
	a.diagnostics <- struct{}{}
	for query, want := range map[string]int{
		"q=%ZZ": 400, "q=x&analyze=2": 400, "q=x&analyze=1&analyze=0": 400,
		"q=x&mode=invalid&analyze=1": 400, "q=mouse&mode=ann&analyze=1": 503,
	} {
		recorder := httptest.NewRecorder()
		a.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/search/explain?"+query, nil))
		if recorder.Code != want {
			t.Errorf("%s: got %d, want %d", query, recorder.Code, want)
		}
	}
	if a.metrics.snapshot()["ann"].Requests != 0 {
		t.Fatal("diagnostic requests polluted search counters")
	}
}

func TestPlanProjectionPreservesZeroAndDropsExpressions(t *testing.T) {
	raw := `[{"Plan":{"Node Type":"Limit","Plan Rows":10,"Actual Rows":0,"Actual Loops":1,"Shared Read Blocks":0,
		"Plans":[{"Node Type":"Index Scan","Index Name":"products_hnsw","Plan Rows":100,"Actual Rows":0,"Order By":"private vector"}]},
		"Planning Time":0.44,"Execution Time":2.11}]`
	var plans []explainDocument
	if err := json.Unmarshal([]byte(raw), &plans); err != nil {
		t.Fatal(err)
	}
	plan := plans[0]
	if plan.Plan.Rows == nil || *plan.Plan.Rows != 0 || plan.Plan.Reads == nil ||
		len(plan.Plan.Children) != 1 || plan.Plan.Children[0].Index != "products_hnsw" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	output, err := json.Marshal(plan)
	if err != nil || strings.Contains(string(output), "private vector") {
		t.Fatalf("unexpected plan output: %s, %v", output, err)
	}
}
