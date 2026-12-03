package main

import (
	"cmp"
	"slices"
	"strings"
)

type descriptionMatch struct {
	InDescription []string `json:"in_description,omitempty"`
	InTitle       []string `json:"in_title,omitempty"`
	FromAudience  []string `json:"from_audience,omitempty"`
	Missing       []string `json:"missing,omitempty"`
}

var possessives = strings.NewReplacer("'s", "", "’s", "")

func procurementTerms(input string) []string {
	input = possessives.Replace(strings.ToLower(input))
	return slices.DeleteFunc(uniqueQueryTerms(input), func(term string) bool {
		switch term {
		case "for", "a", "an", "the", "to", "of", "and", "with", "in", "untuk", "dan", "yang", "is", "are", "this", "that", "it", "as", "by", "on", "from", "or", "dengan":
			return true
		}
		return false
	})
}

// Verified audience is already mandatory. Use it as scoring evidence only
// when the draft gives no additional feature to distinguish eligible products.
func descriptionTerms(input, audience string) (features, all []string) {
	all = procurementTerms(input)
	for _, term := range all {
		if !audienceTerm(audience, term) {
			features = append(features, term)
		}
	}
	return features, all
}

func compareDescription(input string, item procurementEvidence) (*descriptionMatch, float64) {
	features, all := descriptionTerms(input, item.Audience)
	if len(all) == 0 {
		return nil, 0
	}
	match := &descriptionMatch{}
	if len(features) == 0 {
		match.FromAudience = all
		return match, 1
	}
	title, description := words(item.Title), words(item.Description)
	for _, t := range features {
		switch {
		case slices.Contains(description, t):
			match.InDescription = append(match.InDescription, t)
		case slices.Contains(title, t):
			match.InTitle = append(match.InTitle, t)
		default:
			match.Missing = append(match.Missing, t)
		}
	}
	return match, 1 - float64(len(match.Missing))/float64(len(features))
}

const descriptionWanted = `
WITH wanted AS (
 SELECT plainto_tsquery('english',$1) AS title_query, to_tsquery('english',$4) AS any_feature,
        plainto_tsquery('english',$5) AS all_features, to_tsquery('english',$6) AS any_title
)
SELECT asin,title,description,category,price::float8 FROM products CROSS JOIN wanted
WHERE asin=$2 OR search_document @@ title_query OR (($3='' OR category=$3) AND
       (search_document @@ all_features OR search_document @@ (any_title && any_feature)))
ORDER BY (asin=$2) DESC,(category=$3) DESC, (search_document @@ all_features) DESC,
         (search_document @@ title_query) DESC, ts_rank(search_document,any_feature) DESC,
         ts_rank_cd(search_document,title_query) DESC,asin LIMIT 48`

const audienceDescriptionSQL = catalogAudienceWanted + catalogAudienceCandidates + `
ORDER BY (asin=$2) DESC, (search_document @@ plainto_tsquery('english',$10)) DESC,
         ts_rank(search_document,to_tsquery('english',$9)) DESC, ts_rank_cd(search_document,title_query) DESC,asin
LIMIT 48`

// Confidence measures agreement with the supplied product fields. Identifiers
// have separate precedence, so an exact identifier can still show a low score.
type matchRanking struct {
	Rank            int      `json:"rank"`
	ConfidenceScore *float64 `json:"confidence_score"`
}

func defaultConfidence(signals map[string]float64) *float64 {
	return confidenceWithWeights(signals, activeCatalogWeights())
}

func confidenceWithWeights(signals map[string]float64, weights catalogWeights) *float64 {
	for _, field := range []string{"title", "description", "category"} {
		if _, ok := signals[field]; ok {
			score := candidateScore(signals, weights)
			return &score
		}
	}
	return nil
}

func compareConfidence(a, b *float64) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return 1
	}
	if b == nil {
		return -1
	}
	return cmp.Compare(*b, *a)
}

func matchTier(kind string) int {
	switch kind {
	case "same_sku":
		return 0
	case "same_asin", "asin":
		return 1
	case "same_spec":
		return 2
	case "similar_sku":
		return 3
	default:
		return 4
	}
}

func rankReferences(items []procurementEvidence) []procurementEvidence {
	weights := activeCatalogWeights()
	for i := range items {
		items[i].ConfidenceScore = confidenceWithWeights(items[i].Signals, weights)
	}
	slices.SortStableFunc(items, func(a, b procurementEvidence) int {
		if order := cmp.Compare(matchTier(a.Evidence), matchTier(b.Evidence)); order != 0 {
			return order
		}
		return compareConfidence(a.ConfidenceScore, b.ConfidenceScore)
	})
	items = items[:min(12, len(items))]
	for i := range items {
		items[i].Rank = i + 1
	}
	return items
}

func rankMaster(items []procurementMatch) {
	weights := activeCatalogWeights()
	for i := range items {
		items[i].ConfidenceScore = confidenceWithWeights(items[i].Signals, weights)
	}
	slices.SortStableFunc(items, func(a, b procurementMatch) int {
		if order := cmp.Compare(matchTier(a.Kind), matchTier(b.Kind)); order != 0 {
			return order
		}
		if order := compareConfidence(a.HybridScore, b.HybridScore); order != 0 {
			return order
		}
		return compareConfidence(a.ConfidenceScore, b.ConfidenceScore)
	})
	for i := range items {
		items[i].Rank = i + 1
	}
}
