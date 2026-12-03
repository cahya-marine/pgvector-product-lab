package main

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

type apparelAudience struct {
	key   string
	terms []string
}

var men = apparelAudience{"men", strings.Fields("men mens man gentlemen gentleman pria lelaki")}
var women = apparelAudience{"women", strings.Fields("women womens woman ladies lady wanita perempuan")}
var adultTerms = strings.Fields("adult adults dewasa")
var adults = apparelAudience{"adult", slices.Concat(adultTerms, men.terms, women.terms)}
var children = apparelAudience{"child", strings.Fields("baby babies infant infants newborn newborns toddler toddlers kid kids child children boys boy girls girl youth bayi balita anak")}

// Drop explicit exclusions and incidental mentions before looking for an audience.
var incidental = `(not|never) (suitable |intended |designed )?for (use by )?(` +
	strings.Join(slices.Concat(adults.terms, children.terms), "|") +
	`)|(adult|parental) supervision|with adult assistance`
var incidentalText = regexp.MustCompile(`(?i)\b(?:` + incidental + `)\b`)

func audienceIn(text string) (*apparelAudience, bool) {
	terms := words(incidentalText.ReplaceAllString(text, " "))
	has := func(group apparelAudience) bool {
		return slices.ContainsFunc(terms, func(t string) bool { return slices.Contains(group.terms, t) })
	}
	if has(children) {
		return &children, has(adults)
	}
	m, w := has(men), has(women)
	switch {
	case m && !w:
		return &men, false
	case w && !m:
		return &women, false
	case has(adults):
		return &adults, false
	default:
		return nil, false
	}
}

func requestedAudience(p procurementInput) *apparelAudience {
	if procurementKey(p.Category) != "clothing shoes and jewelry" || p.sizeUM > 0 {
		return nil
	}
	desc, mixed := audienceIn(p.Description)
	if mixed {
		return nil
	}
	title, titleMixed := audienceIn(p.Name)
	if desc == &adults && !titleMixed && (title == &men || title == &women) {
		return title
	}
	if desc != nil {
		return desc
	}
	if titleMixed {
		return nil
	}
	return title
}

func audienceTerm(key, term string) bool {
	switch key {
	case men.key:
		return slices.Contains(men.terms, term) || slices.Contains(adultTerms, term)
	case women.key:
		return slices.Contains(women.terms, term) || slices.Contains(adultTerms, term)
	case adults.key:
		return slices.Contains(adults.terms, term)
	case children.key:
		return slices.Contains(children.terms, term)
	default:
		return false
	}
}

// Expand only generic garment nouns. Other descriptors such as "winter"
// still have to match. Tokens from words() contain only letters and digits.
var garmentTerms = strings.Fields("clothes clothing apparel outerwear coat coats jacket jackets parka parkas sweater sweaters sweatshirt sweatshirts snowsuit snowsuits pants trousers shirt shirts dress dresses hoodie hoodies")

func genericGarment(term string) bool {
	return term == "clothes" || term == "clothing" || term == "apparel"
}
func apparelTitleQuery(title string, audience *apparelAudience) string {
	// The separate audience query covers aliases even when the title contains
	// only "men", "pria" or a possessive spelling.
	title = possessives.Replace(strings.ToLower(title))
	terms := slices.DeleteFunc(uniqueQueryTerms(title), func(t string) bool {
		return audienceTerm(audience.key, t) || t == "for" || t == "untuk" || t == "the"
	})
	if len(terms) == 0 {
		return strings.Join(audience.terms, " | ")
	}
	for i, term := range terms {
		if genericGarment(term) {
			terms[i] = "(" + strings.Join(garmentTerms, " | ") + ")"
		}
	}
	return strings.Join(terms, " & ")
}

// Both age evidence and product category are checked before LIMIT. An exact
// identifier may bypass title terms but must still satisfy these constraints.
const catalogAudienceWanted = `
WITH wanted AS (
  SELECT to_tsquery('english', $1) AS title_query, to_tsquery('english', $4) AS audience_query
)`

const catalogAudienceCandidates = `
SELECT asin, title, description, category, price::float8
FROM products CROSS JOIN wanted
CROSS JOIN LATERAL (
  SELECT regexp_replace(products.title, $7, ' ', 'gi') AS t,
         regexp_replace(products.description, $7, ' ', 'gi') AS d
) AS clean
WHERE category = $3 AND (search_document @@ (title_query && audience_query) OR asin = $2)
  AND clean.t !~* $6 AND (clean.t ~* $5 OR
       (clean.d ~* $5 AND clean.d !~* $6 AND ($8 = '' OR clean.t !~* $8)))`

const catalogAudienceSQL = catalogAudienceWanted + catalogAudienceCandidates + `
ORDER BY (asin = $2) DESC, ts_rank_cd(search_document, title_query) DESC, asin
LIMIT 12`

// With only an audience, there are no product words to rank. Keep an
// eligible exact ASIN and fetch up to 12 others in primary-key order.
const audienceOnlySQL = catalogAudienceWanted + ", eligible AS NOT MATERIALIZED (" + catalogAudienceCandidates + `)
SELECT * FROM (
  SELECT * FROM eligible WHERE asin = $2
  UNION ALL
  (SELECT * FROM eligible WHERE asin <> $2 ORDER BY asin LIMIT 12)
) AS shortlist
ORDER BY (asin = $2) DESC, asin LIMIT 12`

func audiencePatterns(audience *apparelAudience) []any {
	other := &children
	if audience == &children {
		other = &adults
	}
	pattern := func(terms []string) string { return `\m(` + strings.Join(terms, "|") + `)\M` }
	opposite := ""
	switch audience {
	case &men:
		opposite = pattern(women.terms)
	case &women:
		opposite = pattern(men.terms)
	}
	return []any{pattern(audience.terms), pattern(other.terms), `\m(` + incidental + `)\M`, opposite}
}

func titleCandidates(ctx context.Context, tx pgx.Tx, draft procurementInput, asin string, audience *apparelAudience) ([]procurementEvidence, error) {
	items, err := rawTitleCandidates(ctx, tx, draft, asin, audience)
	if err != nil {
		return nil, err
	}
	return rankReferences(items), nil
}

func rawTitleCandidates(ctx context.Context, tx pgx.Tx, draft procurementInput, asin string, audience *apparelAudience) ([]procurementEvidence, error) {
	statement := catalogTitleSQL
	args := []any{draft.Name, asin, draft.Category}
	if audience != nil {
		titleQuery := apparelTitleQuery(draft.Name, audience)
		audienceQuery := strings.Join(audience.terms, " | ")
		args[0] = titleQuery
		// The form accepts free-text category names with spaces or underscores.
		args[2] = "Clothing_Shoes_and_Jewelry"
		statement = catalogAudienceSQL
		if titleQuery == audienceQuery {
			statement = audienceOnlySQL
		}
		args = append(args, audienceQuery)
		args = append(args, audiencePatterns(audience)...)
	}
	audienceKey := ""
	if audience != nil {
		audienceKey = audience.key
	}
	features, _ := descriptionTerms(draft.Description, audienceKey)
	if len(features) > 0 {
		// Bound the GIN query for long supplier descriptions. Final scoring uses all features.
		retrievalTerms := features[:min(16, len(features))]
		args = append(args, strings.Join(retrievalTerms, " | "), strings.Join(retrievalTerms, " "))
		statement = descriptionWanted
		if audience != nil {
			statement = audienceDescriptionSQL
		} else {
			args = append(args, strings.Join(procurementTerms(draft.Name), " | "))
		}
	}
	if audience == nil && marineCategory(draft.Category) {
		titleTerms := procurementTerms(draft.Name)
		featureTerms := features[:min(16, len(features))]
		statement = marineCandidatesSQL
		args = []any{strings.Join(titleTerms, " "), asin, draft.Category,
			strings.Join(featureTerms, " "), strings.Join(titleTerms, " | "), strings.Join(featureTerms, " | ")}
	}
	rows, err := tx.Query(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (procurementEvidence, error) {
		var item procurementEvidence
		if err := row.Scan(&item.ASIN, &item.Title, &item.Description, &item.Category, &item.Price); err != nil {
			return item, err
		}
		item.Evidence = "title_terms"
		if item.ASIN == asin {
			item.Evidence = "asin"
		}
		if audience != nil {
			item.Audience = audience.key
		}
		item.Signals = referenceSignals(draft, &item)
		if item.Evidence != "asin" && item.DescriptionMatch != nil && len(item.DescriptionMatch.InDescription)+len(item.DescriptionMatch.InTitle) > 0 {
			item.Evidence = "description_terms"
		}
		return item, nil
	})
	return items, err
}

// Normalize punctuation on both sides so dimensional variants such as 1/2,
// 2.5 and BSP-T remain retrievable after a supplier reformats a title.
const marineCandidatesSQL = `
WITH wanted AS (
 SELECT plainto_tsquery('english',$1) AS title_query,
        CASE WHEN $4='' THEN NULL::tsquery ELSE plainto_tsquery('english',$4) END AS features,
        CASE WHEN $5='' THEN NULL::tsquery ELSE to_tsquery('english',$5) END AS any_title,
        CASE WHEN $6='' THEN NULL::tsquery ELSE to_tsquery('english',$6) END AS any_feature
)
SELECT asin,title,description,category,price::float8
FROM master_barang CROSS JOIN wanted
WHERE embedding IS NOT NULL AND (asin=$2 OR (lower(replace(category,'_',' '))=lower(replace($3,'_',' ')) AND (
 to_tsvector('english',regexp_replace(lower(name || ' ' || description),'[^[:alnum:]]+',' ','g')) @@ title_query
 OR to_tsvector('english',regexp_replace(lower(name || ' ' || description),'[^[:alnum:]]+',' ','g')) @@ features
 OR to_tsvector('english',regexp_replace(lower(name || ' ' || description),'[^[:alnum:]]+',' ','g')) @@ (any_title && any_feature)
)))
ORDER BY (asin=$2) DESC,
 (to_tsvector('english',regexp_replace(lower(name),'[^[:alnum:]]+',' ','g')) @@ title_query) DESC,
 ts_rank_cd(to_tsvector('english',regexp_replace(lower(name || ' ' || description),'[^[:alnum:]]+',' ','g')),title_query) DESC,asin
LIMIT 96`

type unmatchedASIN struct {
	ASIN  string `json:"asin"`
	Title string `json:"title"`
}

func findUnmatchedASIN(ctx context.Context, tx pgx.Tx, asin string) (*unmatchedASIN, error) {
	var product unmatchedASIN
	err := tx.QueryRow(ctx, `SELECT asin,title FROM products WHERE asin=$1`, asin).Scan(&product.ASIN, &product.Title)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &product, err
}
