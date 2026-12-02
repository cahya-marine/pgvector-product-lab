package main

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"
)

const sampleWindow = 256

var searchModes = [...]string{"hybrid", "ann", "lexical", "exact"}

type searchTiming struct {
	Rerank    float64 `json:"rerank,omitempty"`
	Embedding float64 `json:"embedding"`
	DB        float64 `json:"search_db"`
	Total     float64 `json:"total"`
}

type modeCounters struct {
	started, completed, succeeded, failed, canceled, busy uint64
	samples                                               [sampleWindow]searchTiming
}

type searchMetrics struct {
	mu    sync.Mutex
	modes map[string]*modeCounters
}

type percentiles struct {
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	P99 float64 `json:"p99"`
}

type modeSnapshot struct {
	Requests  uint64       `json:"requests"`
	Succeeded uint64       `json:"succeeded"`
	Failed    uint64       `json:"failed"`
	Canceled  uint64       `json:"canceled"`
	Busy      uint64       `json:"busy"`
	InFlight  uint64       `json:"in_flight"`
	Samples   int          `json:"samples"`
	Total     *percentiles `json:"total_ms"`
	DB        *percentiles `json:"db_ms"`
	Embedding *percentiles `json:"embedding_ms"`
}

func newSearchMetrics() *searchMetrics {
	m := &searchMetrics{modes: make(map[string]*modeCounters, len(searchModes))}
	for _, mode := range searchModes {
		m.modes[mode] = new(modeCounters)
	}
	return m
}

func (m *searchMetrics) start(mode string) *modeCounters {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.modes[mode]
	c.started++
	return c
}

func (m *searchMetrics) finish(c *modeCounters, status int, overloaded bool, timing searchTiming) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.completed++
	switch status {
	case http.StatusOK:
		c.samples[c.succeeded%sampleWindow] = timing
		c.succeeded++
	case 499:
		c.canceled++
	default:
		c.failed++
		if overloaded {
			c.busy++
		}
	}
}

func (m *searchMetrics) snapshot() map[string]modeSnapshot {
	copies := make(map[string]modeCounters, len(searchModes))
	m.mu.Lock()
	for _, mode := range searchModes {
		copies[mode] = *m.modes[mode]
	}
	m.mu.Unlock()

	result := make(map[string]modeSnapshot, len(searchModes))
	for mode, c := range copies {
		size := int(min(c.succeeded, sampleWindow))
		s := modeSnapshot{
			Requests: c.completed, Succeeded: c.succeeded, Failed: c.failed,
			Canceled: c.canceled, Busy: c.busy, InFlight: c.started - c.completed, Samples: size,
		}
		if size > 0 {
			total, db, embedding := make([]float64, size), make([]float64, size), make([]float64, size)
			for i, timing := range c.samples[:size] {
				total[i], db[i], embedding[i] = timing.Total, timing.DB, timing.Embedding
			}
			s.Total, s.DB = latencyPercentiles(total), latencyPercentiles(db)
			if mode != "lexical" {
				s.Embedding = latencyPercentiles(embedding)
			}
		}
		result[mode] = s
	}
	return result
}

func latencyPercentiles(values []float64) *percentiles {
	sort.Float64s(values)
	at := func(p int) float64 { return values[(len(values)*p+99)/100-1] }
	return &percentiles{P50: at(50), P95: at(95), P99: at(99)}
}

type statusWriter struct {
	http.ResponseWriter
	status int
	busy   bool
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

type catalogOverview struct {
	Status         string           `json:"status"`
	Products       *int64           `json:"committed_products"`
	IndexBytes     *int64           `json:"index_bytes"`
	SeedTarget     *int64           `json:"seed_target"`
	Published      bool             `json:"published"`
	Embedding      string           `json:"embedding"`
	ModelVersion   string           `json:"model_version,omitempty"`
	Categories     []string         `json:"categories"`
	CategoryCounts map[string]int64 `json:"category_counts"`
}

func (a *app) observability(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 900*time.Millisecond)
	defer cancel()

	catalog := catalogOverview{Status: "unavailable", Embedding: "unknown"}
	err := a.db.QueryRow(ctx, "SELECT committed_products, index_bytes, published, embedding_version, categories, seed_target, category_counts FROM catalog_overview").
		Scan(&catalog.Products, &catalog.IndexBytes, &catalog.Published, &catalog.ModelVersion, &catalog.Categories, &catalog.SeedTarget, &catalog.CategoryCounts)
	if err == nil {
		catalog.Status = "preparing"
		if catalog.Published {
			catalog.Status = "ready"
		}
	}
	remote, err := a.embed(ctx, "")
	switch {
	case err != nil || remote.Dimensions != 384 || remote.Version == "":
		catalog.Embedding = "unavailable"
	case catalog.ModelVersion != "" && remote.Version != catalog.ModelVersion:
		catalog.Embedding = "mismatch"
	default:
		catalog.Embedding = "ready"
	}

	pool := a.db.Stat()
	writeJSON(w, http.StatusOK, map[string]any{
		"uptime_seconds": int64(time.Since(a.started).Seconds()),
		"sample_window":  sampleWindow,
		"modes":          a.metrics.snapshot(),
		"catalog":        catalog,
		"db_pool": map[string]int32{
			"acquired": pool.AcquiredConns(), "idle": pool.IdleConns(), "max": pool.MaxConns(),
		},
	})
}
