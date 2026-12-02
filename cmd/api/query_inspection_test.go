package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestInspectExecutedLexicalQuery(t *testing.T) {
	params := searchParams{Mode: "lexical", Limit: 3, Query: `laptop's USB\C $1`}
	statement, args := searchSQL(params, "")
	got := inspectQuery(statement, args, params)
	if got.Template != statement || !reflect.DeepEqual(got.Parameters, []any{3, params.Query}) {
		t.Fatalf("inspection changed the executed statement or binds: %+v", got)
	}
	if count := strings.Count(got.DataGrip, `E'laptop''s USB\\C $1'`); count != 2 ||
		!strings.HasSuffix(got.DataGrip, "LIMIT 3;") {
		t.Fatalf("unexpected console SQL: %s", got.DataGrip)
	}
}

func TestInspectExecutedHybridQuery(t *testing.T) {
	price := 0.45
	params := searchParams{Mode: "hybrid", Limit: 50, Candidates: 100, EF: 70, MinPrice: &price, Query: "usb hub"}
	statement, args := searchSQL(params, "[1,2,3]")
	got := inspectQuery(statement, args, params)
	for _, want := range []string{
		"BEGIN READ ONLY;", "SET LOCAL hnsw.ef_search = 70;",
		"SET LOCAL hnsw.iterative_scan = 'strict_order';",
		"E'[1,2,3]'::text::vector", "price >= 0.45::float8::numeric",
		"LIMIT 100", "LIMIT 50;", "COMMIT;",
	} {
		if !strings.Contains(got.DataGrip, want) {
			t.Errorf("console SQL missing %q: %s", want, got.DataGrip)
		}
	}
	if sqlBind.MatchString(got.DataGrip) {
		t.Fatalf("console SQL contains unresolved parameters: %s", got.DataGrip)
	}
}
