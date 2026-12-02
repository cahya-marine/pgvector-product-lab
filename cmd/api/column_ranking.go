package main

import (
	"strings"
	"unicode"
)

type columnWeights struct {
	Title       int `json:"title"`
	Description int `json:"description"`
}

type columnScore struct {
	Matched []string `json:"matched_terms"`
	Total   int      `json:"total_terms"`
	Weight  int      `json:"max_points"`
	Points  int      `json:"points"`
}

type columnScores struct {
	Title       columnScore `json:"title"`
	Description columnScore `json:"description"`
}

func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

func uniqueQueryTerms(query string) []string {
	seen := make(map[string]bool)
	terms := make([]string, 0)
	for _, term := range words(query) {
		if !seen[term] {
			terms = append(terms, term)
			seen[term] = true
		}
	}
	return terms
}

func scoreColumn(text string, terms []string, weight int) columnScore {
	present := make(map[string]bool)
	for _, word := range words(text) {
		present[word] = true
	}
	score := columnScore{Matched: []string{}, Total: len(terms), Weight: weight}
	for _, term := range terms {
		if present[term] {
			score.Matched = append(score.Matched, term)
		}
	}
	if score.Total > 0 {
		// Round weight * fraction matched to the nearest whole point.
		score.Points = (weight*len(score.Matched) + score.Total/2) / score.Total
	}
	return score
}
