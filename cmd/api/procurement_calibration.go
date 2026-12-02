package main

import (
	"context"
	"math"
	"math/rand"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Keep sampling proportional to catalog size. Interleave categories inside
// the sampled pages so a large category cannot fill all 48 probe slots.
const calibrationSampleSQL = `
WITH sample AS (
  SELECT asin, title, description, category,
         row_number() OVER (PARTITION BY category ORDER BY md5(asin)) AS n
  FROM products TABLESAMPLE SYSTEM ($1) REPEATABLE (41) WHERE asin IS NOT NULL
)
SELECT asin, title, description, category FROM sample
ORDER BY n, category LIMIT 48`

type catalogWeights struct {
	Title       int `json:"title"`
	Description int `json:"description"`
	Category    int `json:"category"`
}

var catalogProfiles = []catalogWeights{
	{45, 50, 5}, {70, 25, 5}, {55, 40, 5}, {60, 25, 15}, {25, 70, 5}, {100, 0, 0},
}

type calibrationProbe struct {
	target     string
	candidates []procurementEvidence
}

type calibrationMetric struct {
	Queries     int     `json:"queries"`
	Retrieved   int     `json:"retrieved"`
	Competitive int     `json:"competitive"`
	MRR         float64 `json:"mrr_at_12"`
}

type calibrationResult struct {
	Status     string            `json:"status"`
	Weights    catalogWeights    `json:"weights"`
	Baseline   calibrationMetric `json:"baseline_validation"`
	Validation calibrationMetric `json:"validation"`
	Training   calibrationMetric `json:"training"`
}

func candidateScore(signals map[string]float64, w catalogWeights) float64 {
	var points float64
	var total int
	for _, field := range []struct {
		key    string
		weight int
	}{
		{"title", w.Title}, {"description", w.Description}, {"category", w.Category},
	} {
		if value, ok := signals[field.key]; ok {
			points += value * float64(field.weight)
			total += field.weight
		}
	}
	if total == 0 {
		return 0
	}
	return math.Round(1000*points/float64(total)) / 10
}

func evaluateProfile(probes []calibrationProbe, weights catalogWeights) calibrationMetric {
	result := calibrationMetric{Queries: len(probes)}
	for _, probe := range probes {
		target := slices.IndexFunc(probe.candidates, func(p procurementEvidence) bool { return p.ASIN == probe.target })
		if target < 0 {
			continue
		}
		result.Retrieved++
		if len(probe.candidates) > 1 {
			result.Competitive++
		}
		targetScore := candidateScore(probe.candidates[target].Signals, weights)
		rank := 1
		for i, p := range probe.candidates {
			score := candidateScore(p.Signals, weights)
			if score > targetScore || (score == targetScore && i < target) {
				rank++
			}
		}
		result.MRR += 1 / float64(rank)
	}
	if result.Queries > 0 {
		result.MRR /= float64(result.Queries)
	}
	return result
}

func chooseProfile(training, validation []calibrationProbe) calibrationResult {
	base := catalogProfiles[0]
	result := calibrationResult{Status: "baseline", Weights: base, Training: evaluateProfile(training, base), Baseline: evaluateProfile(validation, base)}
	result.Validation = result.Baseline
	if result.Training.Competitive < 6 || result.Baseline.Competitive < 3 {
		result.Status = "insufficient"
		return result
	}
	best := base
	bestTrain := result.Training
	for _, weights := range catalogProfiles[1:] {
		if metric := evaluateProfile(training, weights); metric.MRR > bestTrain.MRR {
			best, bestTrain = weights, metric
		}
	}
	if best != base {
		if holdout := evaluateProfile(validation, best); holdout.MRR > result.Baseline.MRR {
			result.Status, result.Weights, result.Training, result.Validation = "calibrated", best, bestTrain, holdout
		}
	}
	return result
}

func calibrationDraft(product procurementEvidence, variant int) procurementInput {
	// Supplier drafts can put a product feature in the title, move a model
	// name into the description, or omit the description altogether.
	asin := strings.ToLower(product.ASIN)
	withoutID := func(text string) []string {
		return slices.DeleteFunc(uniqueQueryTerms(text), func(term string) bool { return term == asin })
	}
	title, desc := withoutID(product.Title), withoutID(product.Description)
	name := append([]string(nil), title[:min(3, len(title))]...)
	details := append([]string(nil), desc[:min(6, len(desc))]...)
	switch variant % 3 {
	case 0:
		details = nil
	case 1:
		if len(desc) > 0 {
			name = append(name[:min(2, len(name))], desc[0])
		}
	case 2:
		details = append(details, title[min(3, len(title)):min(6, len(title))]...)
	}
	return procurementInput{Name: strings.Join(name, " "), Description: strings.Join(details, " "), Category: product.Category}
}

func (a *app) calibrateProcurement(w http.ResponseWriter, r *http.Request) {
	if a.db == nil {
		handleError(w, errCatalog)
		return
	}
	if !acquire(a.diagnostics) {
		busy(w)
		return
	}
	defer func() { <-a.diagnostics }()
	ctx, cancel := context.WithTimeout(r.Context(), a.exactTimeout)
	defer cancel()
	var probes []calibrationProbe
	err := a.searchTransaction(ctx, searchParams{Mode: "lexical"}, func(tx pgx.Tx) error {
		var count int64
		var published bool
		if err := tx.QueryRow(ctx, "SELECT committed_products, published FROM catalog_overview").Scan(&count, &published); err != nil {
			return err
		}
		if !published {
			return errCatalog
		}
		percent := math.Min(100, 100*2048/float64(max(count, 1)))
		rows, err := tx.Query(ctx, calibrationSampleSQL, percent)
		if err != nil {
			return err
		}
		sample, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (procurementEvidence, error) {
			var p procurementEvidence
			err := row.Scan(&p.ASIN, &p.Title, &p.Description, &p.Category)
			return p, err
		})
		if err != nil {
			return err
		}
		rand.New(rand.NewSource(41)).Shuffle(len(sample), func(i, j int) { sample[i], sample[j] = sample[j], sample[i] })
		for i, product := range sample {
			draft := calibrationDraft(product, i)
			if draft.Name == "" {
				continue
			}
			matches, err := titleCandidates(ctx, tx, draft, "", requestedAudience(draft))
			if err != nil {
				return err
			}
			probes = append(probes, calibrationProbe{product.ASIN, matches})
		}
		return nil
	})
	if err != nil {
		handleError(w, err)
		return
	}
	cut := len(probes) * 2 / 3
	writeJSON(w, http.StatusOK, chooseProfile(probes[:cut], probes[cut:]))
}
