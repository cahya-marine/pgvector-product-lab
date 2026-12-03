package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
)

// Keep sampling proportional to catalog size. Interleave categories inside
// the sampled pages so a large category cannot fill all 48 probe slots.
const calibrationSampleSQL = `
WITH sample AS (
  SELECT asin, title, description, category,
         row_number() OVER (PARTITION BY category ORDER BY md5(asin)) AS n
  FROM master_barang TABLESAMPLE SYSTEM ($1) REPEATABLE (41)
  WHERE embedding IS NOT NULL
)
SELECT asin, title, description, category FROM sample
ORDER BY n, category LIMIT 240`

type catalogWeights struct {
	Title       int `json:"title"`
	Description int `json:"description"`
	Category    int `json:"category"`
}

var catalogProfiles = calibrationProfiles()
var tunedWeights atomic.Pointer[catalogWeights]

func calibrationProfiles() []catalogWeights {
	profiles := []catalogWeights{{45, 50, 5}, {70, 25, 5}, {55, 40, 5}, {60, 25, 15}, {25, 70, 5}, {100, 0, 0}}
	for title := 0; title <= 100; title += 5 {
		for description := 0; description <= 100-title; description += 5 {
			profile := catalogWeights{title, description, 100 - title - description}
			if !slices.Contains(profiles, profile) {
				profiles = append(profiles, profile)
			}
		}
	}
	return profiles
}

func activeCatalogWeights() catalogWeights {
	if weights := tunedWeights.Load(); weights != nil {
		return *weights
	}
	return catalogProfiles[0]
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
	Top1        float64 `json:"top1"`
	Recall      float64 `json:"recall_at_12"`
}

type calibrationResult struct {
	Status     string            `json:"status"`
	Weights    catalogWeights    `json:"weights"`
	Baseline   calibrationMetric `json:"baseline_validation"`
	Validation calibrationMetric `json:"validation"`
	Training   calibrationMetric `json:"training"`
	Profiles   int               `json:"profiles_tested"`
	Products   int               `json:"sample_products"`
	Split      string            `json:"split"`
	Persisted  bool              `json:"persisted"`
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
		if rank <= 12 {
			result.Retrieved++
			result.MRR += 1 / float64(rank)
			if rank == 1 {
				result.Top1++
			}
		}
	}
	if result.Queries > 0 {
		result.MRR /= float64(result.Queries)
		result.Top1 /= float64(result.Queries)
		result.Recall = float64(result.Retrieved) / float64(result.Queries)
	}
	return result
}

func chooseProfile(training, validation []calibrationProbe) calibrationResult {
	base := catalogProfiles[0]
	result := calibrationResult{Status: "baseline", Weights: base, Training: evaluateProfile(training, base), Baseline: evaluateProfile(validation, base), Profiles: len(catalogProfiles), Split: "product-family holdout"}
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
		if holdout := evaluateProfile(validation, best); holdout.MRR > result.Baseline.MRR && holdout.Top1 >= result.Baseline.Top1 && holdout.Recall >= result.Baseline.Recall {
			result.Status, result.Weights, result.Training, result.Validation = "calibrated", best, bestTrain, holdout
		}
	}
	return result
}

func calibrationDraft(product procurementEvidence, variant int) procurementInput {
	// Supplier drafts can put a product feature in the title, move a model
	// name into the description, or omit the description altogether.
	asin := strings.ToLower(product.ASIN)
	sourceSKU := ""
	if strings.HasPrefix(asin, "wss0") && len(asin) == 10 {
		sourceSKU = asin[4:]
	}
	withoutID := func(text string) []string {
		text = supplierBoilerplate.ReplaceAllString(text, " ")
		return slices.DeleteFunc(procurementTerms(text), func(term string) bool { return term == asin || term == sourceSKU })
	}
	title, desc := withoutID(product.Title), withoutID(product.Description)
	name := append([]string(nil), title...)
	details := append([]string(nil), desc[:min(12, len(desc))]...)
	switch variant % 3 {
	case 0:
		details = nil
	case 1:
		name = name[:min(3, len(name))]
		details = append(append([]string(nil), title[min(3, len(title)):]...), details...)
	case 2:
		name = append([]string(nil), title[:min(4, len(title))]...)
		details = append(append([]string(nil), title[min(4, len(title)):]...), details...)
	}
	return procurementInput{Name: strings.Join(name, " "), Description: strings.Join(details, " "), Category: product.Category}
}

var supplierBoilerplate = regexp.MustCompile(`(?i)wilhelmsen product number\s*\d+\.?`)

func calibrationValidation(product procurementEvidence) bool {
	// Numeric size/model variants of a family must never straddle the split.
	parts := slices.DeleteFunc(procurementTerms(product.Title), func(term string) bool {
		return strings.ContainsAny(term, "0123456789")
	})
	group := strings.Join(parts[:min(3, len(parts))], " ")
	hash := sha256.Sum256([]byte(product.Category + ":" + group))
	return hash[0]%3 == 0
}

func validCatalogWeights(weights catalogWeights) bool {
	return weights.Title >= 0 && weights.Description >= 0 && weights.Category >= 0 &&
		weights.Title <= 100 && weights.Description <= 100 && weights.Category <= 100 &&
		weights.Title+weights.Description+weights.Category == 100
}

func (a *app) loadCatalogTuning(ctx context.Context) {
	var data []byte
	if a.db != nil && a.db.QueryRow(ctx, "SELECT tuning_weights FROM catalog_state WHERE singleton").Scan(&data) == nil {
		var weights catalogWeights
		if json.Unmarshal(data, &weights) == nil && validCatalogWeights(weights) {
			tunedWeights.Store(&weights)
		}
	}
}

func (a *app) catalogTuning(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"weights": activeCatalogWeights(), "profiles": len(catalogProfiles)})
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
	var training, validation []calibrationProbe
	var sampleProducts int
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
		sampleProducts = len(sample)
		for _, product := range sample {
			for variant := 0; variant < 3; variant++ {
				draft := calibrationDraft(product, variant)
				if draft.Name == "" {
					continue
				}
				matches, err := rawTitleCandidates(ctx, tx, draft, "", requestedAudience(draft))
				if err != nil {
					return err
				}
				probe := calibrationProbe{product.ASIN, matches}
				if calibrationValidation(product) {
					validation = append(validation, probe)
				} else {
					training = append(training, probe)
				}
			}
		}
		return nil
	})
	if err != nil {
		handleError(w, err)
		return
	}
	result := chooseProfile(training, validation)
	result.Products = sampleProducts
	if result.Status != "insufficient" && a.procurementDB != nil {
		result.Persisted = true
		weights, _ := json.Marshal(result.Weights)
		report, _ := json.Marshal(result)
		if _, err := a.procurementDB.Exec(ctx, `UPDATE catalog_state SET tuning_weights=$1::jsonb,
			tuning_report=$2::jsonb,tuning_updated_at=now() WHERE singleton`, string(weights), string(report)); err != nil {
			handleError(w, err)
			return
		}
		tunedWeights.Store(&result.Weights)
		result.Persisted = true
	}
	writeJSON(w, http.StatusOK, result)
}
