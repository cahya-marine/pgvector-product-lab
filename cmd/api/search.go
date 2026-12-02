package main

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type searchParams struct {
	Query, Mode, Category string
	Limit, Candidates, EF int
	MinPrice, MaxPrice    *float64
}

var (
	categoryPattern = regexp.MustCompile("^[A-Za-z0-9_]{1,80}$")
	asinPattern     = regexp.MustCompile("^[A-Z0-9]{10}$")
	pricePattern    = regexp.MustCompile(`^[0-9]{1,10}(\.[0-9]{1,2})?$`)
)

func parseSearch(query url.Values) (searchParams, error) {
	for key, values := range query {
		switch key {
		case "q", "mode", "category", "limit", "candidates", "ef_search", "min_price", "max_price":
			if len(values) == 1 {
				continue
			}
		}
		return searchParams{}, fmt.Errorf("unknown or repeated parameter: %s", key)
	}
	p := searchParams{
		Query:    strings.TrimSpace(query.Get("q")),
		Mode:     query.Get("mode"),
		Category: query.Get("category"),
	}
	if p.Query == "" || !utf8.ValidString(p.Query) || utf8.RuneCountInString(p.Query) > 256 || strings.ContainsRune(p.Query, 0) {
		return p, errors.New("q must be valid UTF-8 with 1–256 characters")
	}
	switch p.Mode {
	case "":
		p.Mode = "hybrid"
	case "hybrid", "ann", "exact", "lexical":
	default:
		return p, errors.New("mode must be hybrid, ann, exact or lexical")
	}
	if p.Category != "" && !categoryPattern.MatchString(p.Category) {
		return p, errors.New("invalid category")
	}
	var err error
	p.Limit, err = integer(query, "limit", 10, 1, 50)
	if err != nil {
		return p, err
	}
	p.Candidates, err = integer(query, "candidates", 100, p.Limit, 250)
	if err != nil {
		return p, err
	}
	p.EF, err = integer(query, "ef_search", 100, 1, 1000)
	if err != nil {
		return p, err
	}
	p.MinPrice, err = price(query, "min_price")
	if err != nil {
		return p, err
	}
	p.MaxPrice, err = price(query, "max_price")
	if err == nil && p.MinPrice != nil && p.MaxPrice != nil && *p.MinPrice > *p.MaxPrice {
		err = errors.New("min_price cannot exceed max_price")
	}
	return p, err
}

func integer(query url.Values, key string, fallback, minimum, maximum int) (int, error) {
	if !query.Has(key) {
		return fallback, nil
	}
	value, err := strconv.Atoi(query.Get(key))
	if err != nil || value < minimum || value > maximum {
		return 0, fmt.Errorf("%s must be between %d and %d", key, minimum, maximum)
	}
	return value, nil
}

func price(query url.Values, key string) (*float64, error) {
	if !query.Has(key) {
		return nil, nil
	}
	raw := query.Get(key)
	if !pricePattern.MatchString(raw) {
		return nil, fmt.Errorf("%s must be a non-negative price with at most two decimal places", key)
	}
	value, err := strconv.ParseFloat(raw, 64)
	return &value, err
}

func searchSQL(p searchParams, vector string) (string, []any) {
	args := make([]any, 0, 7)
	bind := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	var filters strings.Builder
	if p.Category != "" {
		filters.WriteString(" AND p.category = " + bind(p.Category))
	}
	// Cast from float8 through numeric so comparisons use the numeric B-tree operators.
	if p.MinPrice != nil {
		filters.WriteString(" AND p.price >= " + bind(*p.MinPrice) + "::float8::numeric")
	}
	if p.MaxPrice != nil {
		filters.WriteString(" AND p.price <= " + bind(*p.MaxPrice) + "::float8::numeric")
	}
	where := " AND p.asin IS NOT NULL" + filters.String()
	limit := bind(p.Limit)
	const fields = "p.asin, p.title, p.category, p.description, p.price::float8"
	if p.Mode == "exact" {
		// Only the halfvec expression is indexed. This full-precision distance is the baseline.
		distance := "p.embedding <=> " + bind(vector) + "::text::vector"
		return "SELECT " + fields + ", 1 - (" + distance + ") AS score FROM products p WHERE true" +
			where + " ORDER BY " + distance + ", p.asin LIMIT " + limit, args
	}
	if p.Mode == "lexical" {
		ts := "websearch_to_tsquery('english', " + bind(p.Query) + ")"
		return "SELECT " + fields + ", ts_rank_cd(p.search_document, " + ts + ")::float8 AS score " +
			"FROM products p WHERE p.search_document @@ " + ts + where +
			" ORDER BY score DESC, p.asin LIMIT " + limit, args
	}

	candidates := bind(p.Candidates)
	vec := bind(vector) + "::text::vector"
	halfDistance := "p.embedding::halfvec(384) <=> (" + vec + ")::halfvec(384)"
	dense := "WITH ann AS MATERIALIZED (" +
		"SELECT p.asin FROM products p WHERE true" + where + " ORDER BY " + halfDistance + " LIMIT " + candidates +
		"), dense AS MATERIALIZED (" +
		"SELECT p.asin, p.embedding <=> " + vec + " AS distance FROM ann JOIN products p USING (asin))"
	if p.Mode == "ann" {
		return dense + " SELECT " + fields + ", 1 - d.distance AS score FROM dense d JOIN products p USING (asin)" +
			" ORDER BY d.distance, p.asin LIMIT " + limit, args
	}

	ts := "websearch_to_tsquery('english', " + bind(p.Query) + ")"
	return dense + ", lexical AS MATERIALIZED (" +
		"SELECT p.asin, ts_rank_cd(p.search_document, " + ts + ") AS rank FROM products p " +
		"WHERE p.search_document @@ " + ts + where + " ORDER BY rank DESC, p.asin LIMIT " + candidates +
		"), ranks AS (" +
		"SELECT asin, 1.0 / (60 + row_number() OVER (ORDER BY distance, asin)) AS score FROM dense " +
		"UNION ALL SELECT asin, 1.0 / (60 + row_number() OVER (ORDER BY rank DESC, asin)) FROM lexical" +
		"), fused AS (SELECT asin, sum(score)::float8 AS score FROM ranks GROUP BY asin)" +
		" SELECT " + fields + ", f.score FROM fused f JOIN products p USING (asin)" +
		" ORDER BY f.score DESC, p.asin LIMIT " + limit, args
}

func vectorLiteral(values []float32) (string, error) {
	if len(values) != 384 {
		return "", errors.New("expected 384 embedding dimensions")
	}
	var builder strings.Builder
	builder.Grow(5000)
	builder.WriteByte('[')
	nonzero := false
	for index, value := range values {
		f := float64(value)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", errors.New("embedding contains a non-finite number")
		}
		nonzero = nonzero || value != 0
		if index > 0 {
			builder.WriteByte(',')
		}
		builder.WriteString(strconv.FormatFloat(f, 'g', -1, 32))
	}
	if !nonzero {
		return "", errors.New("embedding has zero magnitude")
	}
	builder.WriteByte(']')
	return builder.String(), nil
}
