package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"
)

const maxRules = 8

type rankingRule struct {
	Title    string   `json:"title_contains,omitempty"`
	Category string   `json:"category,omitempty"`
	MinUSD   *float64 `json:"min_usd,omitempty"`
	MaxUSD   *float64 `json:"max_usd,omitempty"`
	Points   int      `json:"points"`
}

type rankingPolicy struct {
	Window            int            `json:"window"`
	Rules             []rankingRule  `json:"rules"`
	Columns           *columnWeights `json:"column_weights,omitempty"`
	IncludeCandidates bool           `json:"include_candidates,omitempty"`
}

func readRanking(w http.ResponseWriter, r *http.Request, p searchParams) (*rankingPolicy, error) {
	bodyType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || bodyType != "application/json" {
		return nil, errors.New("gunakan Content-Type application/json")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	var policy rankingPolicy
	if err := dec.Decode(&policy); err != nil {
		return nil, fmt.Errorf("JSON ranking tidak valid: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("kirim satu objek JSON")
	}
	if policy.Window < p.Limit || policy.Window > 250 {
		return nil, fmt.Errorf("window harus antara Top K (%d) dan 250", p.Limit)
	}
	if (p.Mode == "ann" || p.Mode == "hybrid") && policy.Window > p.Candidates {
		return nil, errors.New("window melebihi candidates pada tahap retrieval")
	}
	if policy.IncludeCandidates && policy.Columns == nil {
		policy.Columns = &columnWeights{}
	}
	if weights := policy.Columns; weights != nil {
		if weights.Title < 0 || weights.Title > 100 || weights.Description < 0 || weights.Description > 100 {
			return nil, errors.New("bobot tiap kolom harus antara 0 dan 100 poin")
		}
	}
	if len(policy.Rules) > maxRules {
		return nil, fmt.Errorf("maksimal %d aturan", maxRules)
	}
	for i := range policy.Rules {
		if err := policy.Rules[i].validate(); err != nil {
			return nil, fmt.Errorf("aturan %d: %w", i+1, err)
		}
	}
	return &policy, nil
}

func (r *rankingRule) validate() error {
	r.Title = strings.ToLower(strings.TrimSpace(r.Title))
	r.Category = strings.TrimSpace(r.Category)
	if r.Title == "" && r.Category == "" && r.MinUSD == nil && r.MaxUSD == nil {
		return errors.New("isi minimal satu kondisi")
	}
	if utf8.RuneCountInString(r.Title) > 100 || strings.ContainsRune(r.Title, 0) {
		return errors.New("teks judul maksimal 100 karakter tanpa NUL")
	}
	if r.Category != "" && !categoryPattern.MatchString(r.Category) {
		return errors.New("kategori tidak valid")
	}
	for _, value := range []*float64{r.MinUSD, r.MaxUSD} {
		if value != nil && (*value < 0 || *value > 9999999999.99 || *value != math.Round(*value*100)/100) {
			return errors.New("harga harus berupa USD positif atau nol dengan maksimal dua desimal")
		}
	}
	if r.MinUSD != nil && r.MaxUSD != nil && *r.MinUSD > *r.MaxUSD {
		return errors.New("harga minimum melebihi maksimum")
	}
	if r.Points == 0 || r.Points < -100 || r.Points > 100 {
		return errors.New("poin harus antara −100 dan +100, di luar nol")
	}
	return nil
}

func (r rankingRule) matches(product item, lowerTitle string) bool {
	return (r.Title == "" || strings.Contains(lowerTitle, r.Title)) &&
		(r.Category == "" || strings.EqualFold(product.Category, r.Category)) &&
		(r.MinUSD == nil || product.Price != nil && *product.Price >= *r.MinUSD) &&
		(r.MaxUSD == nil || product.Price != nil && *product.Price <= *r.MaxUSD)
}

type rankedItem struct {
	item
	BaseRank  int           `json:"base_rank"`
	FinalRank int           `json:"final_rank"`
	Base      int           `json:"base_points"`
	Final     int           `json:"final_points"`
	Matched   []int         `json:"matched_rules"` // one-based indices into rules
	Columns   *columnScores `json:"column_scores,omitempty"`
}

type rankedResult struct {
	Mode       string        `json:"mode"`
	Window     int           `json:"window"`
	Evaluated  int           `json:"evaluated"`
	Rules      []rankingRule `json:"rules"`
	MatchCount []int         `json:"rule_match_counts"`
	Items      []rankedItem  `json:"items"`
	Candidates []rankedItem  `json:"tuning_candidates,omitempty"`
	Timing     searchTiming  `json:"timing_ms"`
	Query      databaseQuery `json:"database_query"`
}

func rerank(base searchResult, policy rankingPolicy, limit int, query string) rankedResult {
	out := rankedResult{Mode: base.Mode, Window: policy.Window, Evaluated: len(base.Items), Rules: policy.Rules,
		MatchCount: make([]int, len(policy.Rules)), Items: make([]rankedItem, 0, len(base.Items))}
	var terms []string
	if policy.Columns != nil {
		terms = uniqueQueryTerms(query)
	}
	for i, product := range base.Items {
		points := len(base.Items) - i
		row := rankedItem{item: product, BaseRank: i + 1, Base: points, Final: points, Matched: []int{}}
		if weights := policy.Columns; weights != nil {
			row.Columns = &columnScores{
				Title:       scoreColumn(product.Title, terms, weights.Title),
				Description: scoreColumn(product.Description, terms, weights.Description),
			}
			row.Final += row.Columns.Title.Points + row.Columns.Description.Points
		}
		title := strings.ToLower(product.Title)
		for j, rule := range policy.Rules {
			if rule.matches(product, title) {
				row.Final += rule.Points
				row.Matched = append(row.Matched, j+1)
				out.MatchCount[j]++
			}
		}
		out.Items = append(out.Items, row)
	}
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].Final > out.Items[j].Final })
	displayed := min(limit, len(out.Items))
	rankCount := displayed
	if policy.IncludeCandidates {
		rankCount = len(out.Items)
		out.Candidates = out.Items
	}
	for i := range out.Items[:rankCount] {
		out.Items[i].FinalRank = i + 1
	}
	out.Items = out.Items[:displayed]
	return out
}
