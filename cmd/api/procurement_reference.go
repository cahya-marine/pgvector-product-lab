package main

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

type procurementReference struct {
	Audience      string                `json:"audience,omitempty"`
	UnmatchedASIN *unmatchedASIN        `json:"unmatched_asin,omitempty"`
	Status        string                `json:"status"`
	Products      int64                 `json:"products"`
	Matches       []procurementEvidence `json:"matches"`
}

type procurementEvidence struct {
	matchRanking
	DescriptionMatch *descriptionMatch  `json:"description_match,omitempty"`
	Audience         string             `json:"audience,omitempty"`
	ASIN             string             `json:"asin"`
	Title            string             `json:"title"`
	Description      string             `json:"description"`
	Category         string             `json:"category"`
	Price            *float64           `json:"price_usd"`
	Evidence         string             `json:"evidence"`
	Signals          map[string]float64 `json:"signals"`
}

var metricMention = regexp.MustCompile(`(?i)(?:^|[^0-9.,])([0-9]+(?:[.,][0-9]+)?)\s*(mm|cm|m|millimet(?:er|re)s?|centimet(?:er|re)s?|met(?:er|re)s?)\b`)

func referenceSize(um int64, precision int) string {
	scale := [...]int64{1, 10, 100, 1000, 10000, 100000, 1000000}[precision]
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%d.%0*d", um/scale, precision, um%scale), "0"), ".")
}

func referenceSizeQuery(um int64) string {
	var phrases []string
	for _, unit := range []struct {
		short, long string
		precision   int
	}{
		{"mm", "millimeters", 3}, {"cm", "centimeters", 4}, {"m", "meters", 6},
	} {
		number := referenceSize(um, unit.precision)
		for _, text := range []string{number + unit.short, number + " " + unit.short, number + " " + unit.long} {
			phrases = append(phrases, `"`+text+`"`)
		}
	}
	return strings.Join(phrases, " OR ")
}

func containsReferenceSize(text string, um int64) bool {
	for _, match := range metricMention.FindAllStringSubmatch(text, -1) {
		unit := strings.ToLower(match[2])
		precision := 6
		if unit == "mm" || strings.HasPrefix(unit, "milli") {
			precision = 3
		} else if unit == "cm" || strings.HasPrefix(unit, "centi") {
			precision = 4
		}
		whole, fraction, _ := strings.Cut(strings.ReplaceAll(match[1], ",", "."), ".")
		whole = strings.TrimLeft(whole, "0")
		if whole == "" {
			whole = "0"
		}
		if fraction = strings.TrimRight(fraction, "0"); fraction != "" {
			whole += "." + fraction
		}
		if whole == referenceSize(um, precision) {
			return true
		}
	}
	return false
}

const catalogProcurementSQL = `
WITH wanted AS (
  SELECT (plainto_tsquery('english', $1) || plainto_tsquery('english', $2))
      && websearch_to_tsquery('english', $3) AS terms
)
SELECT asin, title, description, category, price::float8
FROM products, wanted
WHERE search_document @@ wanted.terms OR asin = $4
ORDER BY (asin = $4) DESC, ts_rank_cd(search_document, wanted.terms) DESC, asin
LIMIT 40`

const catalogTitleSQL = `
WITH wanted AS (SELECT plainto_tsquery('english', $1) AS terms)
SELECT asin, title, description, category, price::float8
FROM products, wanted
WHERE search_document @@ wanted.terms OR asin = $2
ORDER BY (asin = $2) DESC, (category = $3) DESC, ts_rank_cd(search_document, wanted.terms) DESC, asin
LIMIT 12`

// Missing input fields are omitted so their weights can be excluded from
// every candidate's denominator. Missing evidence on a candidate scores zero.
func referenceSignals(p procurementInput, match *procurementEvidence) map[string]float64 {
	signals := make(map[string]float64, 5)
	addCoverage := func(key, input, candidate string) {
		terms := procurementTerms(input)
		if len(terms) > 0 {
			if key == "title" && match.Audience != "" && slices.ContainsFunc(terms, genericGarment) &&
				slices.ContainsFunc(words(candidate), func(word string) bool { return slices.Contains(garmentTerms, word) }) {
				candidate += " clothes clothing apparel"
			}
			if key == "title" && match.Audience != "" {
				// Audience terms in the draft can be supported by the catalog title.
				for _, term := range terms {
					if audienceTerm(match.Audience, term) {
						candidate += " " + term
					}
				}
			}
			matched := scoreColumn(candidate, terms, 0)
			signals[key] = float64(len(matched.Matched)) / float64(len(terms))
		}
	}
	addCoverage("title", p.Name, match.Title)
	if marineCategory(p.Category) {
		query, candidate := procurementTerms(p.Name), procurementTerms(match.Title)
		if len(query) > 0 {
			matched := scoreColumn(match.Title, query, 0)
			// Precision breaks ties between an exact variant and a title with
			// extra specifications, such as another size or coating.
			signals["title"] = 2 * float64(len(matched.Matched)) / float64(len(query)+len(candidate))
		}
	}
	if detail, score := compareDescription(p.Description, *match); detail != nil {
		match.DescriptionMatch = detail
		signals["description"] = score
	}
	addCoverage("material", p.Material, match.Title+" "+match.Description)
	if category := procurementKey(p.Category); category != "" {
		signals["category"] = 0
		if category == procurementKey(match.Category) {
			signals["category"] = 1
		}
	}
	if p.sizeUM > 0 {
		signals["size"] = 0
		switch {
		case containsReferenceSize(match.Title, p.sizeUM):
			signals["size"] = 1
		case containsReferenceSize(match.Description, p.sizeUM):
			signals["size"] = 0.5
		}
	}
	return signals
}

func marineCategory(category string) bool {
	return strings.HasPrefix(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(category), " ", "_")), "marine_")
}

// The imported catalog supplies reference candidates. The structured master
// handles exact duplicate decisions because catalog dimensions are free text.
func (a *app) procurementReferences(ctx context.Context, p procurementInput) procurementReference {
	result := procurementReference{Status: "unavailable", Matches: []procurementEvidence{}}
	if a.db == nil {
		return result
	}
	var published bool
	if err := a.db.QueryRow(ctx, "SELECT committed_products, published FROM catalog_overview").
		Scan(&result.Products, &published); err != nil {
		return result
	}
	if !published {
		result.Status = "unpublished"
		return result
	}
	family := p.familyKey
	if translated := (map[string]string{
		"baut": "bolt", "mur": "nut", "ring": "washer", "pipa": "pipe",
	})[family]; translated != "" {
		family = translated
	}

	asin := p.CatalogASIN
	if asin == "" && asinPattern.MatchString(p.SKU) {
		asin = p.SKU
	}
	audience := requestedAudience(p)
	if audience != nil {
		result.Audience = audience.key
	}
	err := a.searchTransaction(ctx, searchParams{Mode: "lexical"}, func(tx pgx.Tx) error {
		if p.sizeUM == 0 {
			matches, err := titleCandidates(ctx, tx, p, asin, audience)
			if err != nil {
				return err
			}
			result.Matches = matches
			if audience != nil && asin != "" && !slices.ContainsFunc(matches, func(m procurementEvidence) bool { return m.ASIN == asin }) {
				result.UnmatchedASIN, err = findUnmatchedASIN(ctx, tx, asin)
			}
			return err
		}
		rows, err := tx.Query(ctx, catalogProcurementSQL, p.familyKey, family, referenceSizeQuery(p.sizeUM), asin)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var match procurementEvidence
			if err := rows.Scan(&match.ASIN, &match.Title, &match.Description, &match.Category, &match.Price); err != nil {
				return err
			}
			switch {
			case match.ASIN == asin:
				match.Evidence = "asin"
			case containsReferenceSize(match.Title, p.sizeUM):
				match.Evidence = "title_size"
			case containsReferenceSize(match.Description, p.sizeUM):
				match.Evidence = "description_size"
			default:
				continue
			}
			if len(result.Matches) < 12 {
				match.Signals = referenceSignals(p, &match)
				result.Matches = append(result.Matches, match)
			}
		}
		result.Matches = rankReferences(result.Matches)
		return rows.Err()
	})
	if err != nil {
		result.Matches = []procurementEvidence{}
		return result
	}
	result.Status = "ready"
	return result
}
