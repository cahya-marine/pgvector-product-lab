package main

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestRankingLayers(t *testing.T) {
	price := 50.0
	base := searchResult{Items: []item{
		{ASIN: "a", Category: "Books"},
		{ASIN: "b", Title: "Headphones", Category: "Electronics"},
		{ASIN: "c", Title: "Wireless HEADPHONES", Category: "Electronics", Price: &price},
		{ASIN: "d", Title: "Wireless Headphones", Category: "Other", Price: &price},
	}}
	rules := []rankingRule{
		{Title: "headphones", Category: "electronics", MinUSD: &price, MaxUSD: &price, Points: 5},
		{Title: "wireless", Points: 1}, {Category: "books", Points: -1},
	}
	result := rerank(base, rankingPolicy{Window: 8, Rules: rules}, 2, "")
	if result.Evaluated != 4 || !reflect.DeepEqual(result.MatchCount, []int{1, 2, 1}) || len(result.Items) != 2 {
		t.Fatalf("invalid window or counts: %+v", result)
	}
	first, second := result.Items[0], result.Items[1]
	if first.ASIN != "c" || first.BaseRank != 3 || first.FinalRank != 1 || first.Base != 2 || first.Final != 8 ||
		!reflect.DeepEqual(first.Matched, []int{1, 2}) || second.ASIN != "a" || second.Final != 3 {
		t.Fatalf("score, top-K promotion or stable tie failed: %+v", result.Items)
	}
	plain := rerank(base, rankingPolicy{Window: 8}, 4, "")
	for i, row := range plain.Items {
		if row.ASIN != base.Items[i].ASIN || row.Final != row.Base || row.FinalRank != row.BaseRank {
			t.Fatalf("baseline mismatch: %+v", row)
		}
	}
}

func TestRankEndpointValidation(t *testing.T) {
	handler := (&app{}).routes() // valid input reaches the existing capacity check
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"window":10,"rules":[]}`, 503},
		{`{"window":10,"column_weights":{"title":7,"description":3}}`, 503},
		{`{"window":10,"column_weights":{"title":101}}`, 400},
		{`{"window":10,"column_weights":{"description":-1}}`, 400},
		{`{"window":50,"rules":[{"max_usd":0,"points":-10}]}`, 503},
		{`{"window":2}`, 400}, {`{"window":101}`, 400}, {`{"window":251}`, 400},
		{`{"window":10,"rules":[{"points":1}]}`, 400},
		{`{"window":10,"rules":[{"title_contains":"x","points":0}]}`, 400},
		{`{"window":10,"rules":[{"min_usd":51,"max_usd":50,"points":5}]}`, 400},
		{`{"window":10,"rules":[{"max_usd":1.001,"points":1}]}`, 400},
		{`{"window":10,"rules":[{"sql":"title LIKE '%x%'","points":1}]}`, 400},
		{`{"window":10} {}`, 400},
		{`{"window":10,"rules":[` + strings.Repeat(`{"category":"Books","points":1},`, 8) + `{"category":"Books","points":1}]}`, 400},
	} {
		req := httptest.NewRequest("POST", "/v1/search/rank?q=test", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != tc.status {
			t.Errorf("%s: got %d (%s), want %d", tc.body, res.Code, res.Body.String(), tc.status)
		}
	}
}

func TestColumnContributionsChangeRanking(t *testing.T) {
	base := searchResult{Items: []item{
		{ASIN: "a", Title: "Wired Headphones", Description: "For studio use"},
		{ASIN: "b", Title: "WIRELESS headphones", Description: "Headphonestand and wireless charging"},
	}}
	policy := rankingPolicy{Window: 2, Columns: &columnWeights{Title: 7, Description: 3}, IncludeCandidates: true}
	ranked := rerank(base, policy, 1, "Wireless wireless HEADPHONES!")
	if len(ranked.Items) != 1 || len(ranked.Candidates) != 2 || ranked.Candidates[1].FinalRank != 2 {
		t.Fatalf("tuning should retain the full window and return Top K in items: %+v", ranked)
	}
	row := ranked.Items[0]
	if row.ASIN != "b" || row.BaseRank != 2 || row.FinalRank != 1 || row.Final != 10 {
		t.Fatalf("unexpected ranking: %+v", row)
	}
	if row.Columns.Title.Points != 7 || row.Columns.Description.Points != 2 ||
		!reflect.DeepEqual(row.Columns.Description.Matched, []string{"wireless"}) ||
		row.Columns.Title.Total != 2 || ranked.Candidates[1].Columns.Title.Points != 4 {
		t.Fatalf("unexpected column scores: %+v, %+v", row.Columns, ranked.Candidates[1].Columns)
	}
	if score := scoreColumn("", uniqueQueryTerms("!?"), 7); score.Total != 0 || score.Points != 0 {
		t.Fatalf("empty tokens should give zero points: %+v", score)
	}
}
