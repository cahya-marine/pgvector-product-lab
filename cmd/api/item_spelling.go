package main

import (
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Trigrams retrieve a bounded shortlist. Verify the actual edit before telling
// the user a word may be misspelled: similar marine names often differ in size.
const spellingCandidatesSQL = `
WITH names AS (
    SELECT id FROM master_barang
    WHERE length($1::text)>=3
    ORDER BY lower(name) <->> lower($1) LIMIT 64
), category_names AS (
    SELECT id FROM master_barang
    WHERE length($1)>=2 AND $3<>'' AND lower(replace(category,'_',' '))=lower(replace($3,'_',' '))
    ORDER BY lower(name) <->> lower($1) LIMIT 64
), codes AS (
    SELECT id FROM master_barang WHERE length($2::text)>=5
    ORDER BY regexp_replace(lower(sku),'[^a-z0-9]','','g') <-> $2 LIMIT 48
)
SELECT m.sku,m.name,m.category,m.description,coalesce(m.catalog_asin,''),m.family,
       coalesce(m.size_um,0),m.material,m.specification
FROM master_barang m JOIN (SELECT id FROM names UNION SELECT id FROM category_names UNION SELECT id FROM codes) candidates USING(id)
ORDER BY m.sku`

// Accept one insertion, deletion, substitution or adjacent transposition.
func oneEdit(a, b string) bool {
	x, y := []rune(a), []rune(b)
	if len(x) > len(y) {
		x, y = y, x
	}
	if len(y)-len(x) > 1 {
		return false
	}
	i := 0
	for i < len(x) && x[i] == y[i] {
		i++
	}
	if len(x) != len(y) {
		return slices.Equal(x[i:], y[i+1:])
	}
	if i == len(x) {
		return false
	}
	if slices.Equal(x[i+1:], y[i+1:]) {
		return true
	}
	return i+1 < len(x) && x[i] == y[i+1] && x[i+1] == y[i] && slices.Equal(x[i+2:], y[i+2:])
}

// A number may have a word attached (e.g. 2BARREL). Keep the complete
// numeric prefix and only allow an edit in the descriptive suffix.
func spellingWord(word, other string, hasContext bool) bool {
	if strings.ContainsFunc(word+other, unicode.IsDigit) {
		suffix := strings.TrimLeftFunc(word, unicode.IsDigit)
		target := strings.TrimLeftFunc(other, unicode.IsDigit)
		if strings.TrimSuffix(word, suffix) != strings.TrimSuffix(other, target) ||
			strings.ContainsFunc(suffix+target, unicode.IsDigit) || min(utf8.RuneCountInString(suffix), utf8.RuneCountInString(target)) < 3 {
			return false
		}
		word, other = suffix, target
	}
	n := utf8.RuneCountInString(word)
	return (n >= 3 || (hasContext && n == 2 && utf8.RuneCountInString(other) == 3)) && oneEdit(word, other)
}

// Only join alphabetic tokens. A missing slash in A/C is common, while
// joining the numbers in 1/2 would change the specification to 12.
func joinedSpellingWord(parts []string, word string) bool {
	return len(parts) >= 2 && !strings.ContainsFunc(word, unicode.IsDigit) && parts[0]+parts[1] == word
}

// Recognize a dropped initial in A/C when the rest of the full title agrees.
func missingInitial(query, title []string) bool {
	if len(query) < 2 || len(title) != len(query)+1 {
		return false
	}
	isInitial := func(word string) bool {
		r, size := utf8.DecodeRuneInString(word)
		return size == len(word) && unicode.IsLetter(r)
	}
	for i, word := range title {
		if !isInitial(word) {
			continue
		}
		paired := (i > 0 && isInitial(title[i-1])) || (i+1 < len(title) && isInitial(title[i+1]))
		if paired && slices.Equal(query[:i], title[:i]) && slices.Equal(query[i:], title[i+1:]) {
			return true
		}
	}
	return false
}

func titleSpelling(query, title []string) (float64, bool) {
	if len(query) == 0 {
		return 0, false
	}
	if missingInitial(query, title) {
		letters := utf8.RuneCountInString(strings.Join(title, ""))
		return 1 - 1/float64(letters), true
	}
	best := 0.0
windows:
	for start := range title {
		i, j, edits, letters := 0, start, 0, 0
		for i < len(query) && j < len(title) && edits <= 2 {
			q, t := query[i], title[j]
			letters += utf8.RuneCountInString(t)
			switch {
			case q == t:
			case joinedSpellingWord(title[j:], q):
				j++
				letters += utf8.RuneCountInString(title[j])
				edits++
			case joinedSpellingWord(query[i:], t):
				i++
				edits++
			case spellingWord(q, t, len(query) > 1):
				edits++
			default:
				continue windows
			}
			i++
			j++
		}
		if i == len(query) && edits > 0 && edits <= 2 {
			matched := j - start
			score := (1 - float64(edits)/float64(letters)) * 2 * float64(matched) / float64(matched+len(title))
			best = max(best, score)
		}
	}
	return best, best > 0
}

func (a *app) addSpellingMatches(ctx context.Context, draft procurementInput, result *procurementCheck) error {
	query := words(draft.Name)
	code := strings.Join(words(draft.SKU), "")
	audience := requestedAudience(draft)
	rows, err := a.procurementDB.Query(ctx, spellingCandidatesSQL, draft.Name, code, draft.Category)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := make(map[string]int, len(result.Matches))
	for i, item := range result.Matches {
		seen[item.SKU] = i
	}
	for rows.Next() {
		var item procurementMatch
		var desc string
		var size int64
		if err := rows.Scan(&item.SKU, &item.Name, &item.Category, &desc, &item.CatalogASIN, &item.Family, &size, &item.Material, &item.Specification); err != nil {
			return err
		}
		targetCode := strings.Join(words(item.SKU), "")
		nearCode := item.SKU != draft.SKU && len(code) >= 5 && (code == targetCode || oneEdit(code, targetCode))
		score, nearName := titleSpelling(query, words(item.Name))
		if !nearCode && !nearName {
			continue
		}
		// Require more evidence for a single misspelled fragment outside its category.
		if !nearCode && len(query) == 1 && len(words(item.Name)) > 1 && utf8.RuneCountInString(query[0]) < 5 && draft.Category != "" && procurementKey(draft.Category) != procurementKey(item.Category) {
			continue
		}
		idx, exists := seen[item.SKU]
		if audience != nil && !exists && !nearCode {
			continue
		}
		if exists {
			item = result.Matches[idx]
		} else {
			item.Signals = referenceSignals(draft, &procurementEvidence{Title: item.Name, Category: item.Category, Description: desc})
			if size > 0 {
				item.SizeMM = procurementSizeMM(size)
			}
		}
		if nearName {
			item.SpellingField = "title"
			item.Signals["title"] = max(item.Signals["title"], score)
		}
		if nearCode {
			item.SpellingField = "sku"
		}
		if !exists || matchTier(item.Kind) >= 3 {
			if nearCode {
				item.Kind = "similar_sku"
			} else {
				item.Kind = "spelling"
			}
		}
		if exists {
			result.Matches[idx] = item
		} else {
			result.Matches = append(result.Matches, item)
			result.Total++
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(result.Matches) > 0 && result.Status == "clear" {
		result.Status = "review"
	}
	return nil
}
