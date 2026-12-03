package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCatalogProfileValidation(t *testing.T) {
	target := procurementEvidence{ASIN: "PRODUCT001", Signals: map[string]float64{"title": 0.3, "description": 0.6, "category": 1}}
	other := procurementEvidence{ASIN: "PRODUCT002", Signals: map[string]float64{"title": 1, "description": 0, "category": 1}}
	probe := calibrationProbe{target.ASIN, []procurementEvidence{other, target}}
	probes := make([]calibrationProbe, 9)
	for i := range probes {
		probes[i] = probe
	}
	result := chooseProfile(probes[:6], probes[6:])
	if result.Status != "calibrated" || result.Baseline.MRR != 0.5 || result.Validation.MRR != 1 {
		t.Fatal(result)
	}
	for i := 6; i < 9; i++ {
		probes[i].target = other.ASIN
	}
	if got := chooseProfile(probes[:6], probes[6:]); got.Status != "baseline" || got.Weights != catalogProfiles[0] {
		t.Fatal(got)
	}
	if got := chooseProfile(probes[:6], probes[7:]); got.Status != "insufficient" {
		t.Fatal(got)
	}
	probe.target = "missing"
	if got := evaluateProfile([]calibrationProbe{probe}, catalogProfiles[0]); got.MRR != 0 || got.Retrieved != 0 || got.Queries != 1 {
		t.Fatal(got)
	}
	if s := candidateScore(map[string]float64{"title": 1, "category": 1}, catalogProfiles[0]); s != 100 {
		t.Fatal(s)
	}
}

func TestCatalogTuningPersistencePostgres(t *testing.T) {
	dsn := os.Getenv("CATALOG_TEST_DSN")
	if dsn == "" {
		t.Skip("set CATALOG_TEST_DSN for the PostgreSQL fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	old := tunedWeights.Load()
	t.Cleanup(func() { tunedWeights.Store(old) })
	if _, err := pool.Exec(ctx, `CREATE TEMP TABLE catalog_state(singleton bool,tuning_weights jsonb);
		INSERT INTO catalog_state VALUES (true,'{"title":70,"description":25,"category":5}')`); err != nil {
		t.Fatal(err)
	}
	a := app{db: pool}
	a.loadCatalogTuning(ctx)
	if got := activeCatalogWeights(); got != (catalogWeights{70, 25, 5}) {
		t.Fatal(got)
	}
	if _, err := pool.Exec(ctx, `UPDATE catalog_state SET tuning_weights='{"title":900,"description":0,"category":0}'`); err != nil {
		t.Fatal(err)
	}
	a.loadCatalogTuning(ctx)
	if got := activeCatalogWeights(); got != (catalogWeights{70, 25, 5}) {
		t.Fatal("invalid stored weights were accepted", got)
	}
}

func TestCatalogCalibrationMasksIdentifier(t *testing.T) {
	p := procurementEvidence{ASIN: "B123456789", Title: "B123456789 travel wireless headset black", Description: "B123456789 portable audio", Category: "Electronics"}
	for i := 0; i < 3; i++ {
		d := calibrationDraft(p, i)
		if d.Name == "" || d.CatalogASIN != "" || strings.Contains(strings.ToUpper(d.Name+d.Description), p.ASIN) {
			t.Fatal(d)
		}
	}
	resp := httptest.NewRecorder()
	(&app{}).routes().ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/v1/procurement/calibrate", nil))
	if resp.Code != http.StatusServiceUnavailable {
		t.Fatal(resp.Code)
	}
}

func TestMarineCalibrationMasksSupplierAndKeepsFamiliesTogether(t *testing.T) {
	p := procurementEvidence{ASIN: "WSS0604330", Title: "UNITOR MINI KIT 604330", Description: "Wilhelmsen product number 604330. WSS0604330 Portable oil spill kit", Category: "Marine_Environmental"}
	for variant := 0; variant < 3; variant++ {
		draft := calibrationDraft(p, variant)
		if strings.Contains(strings.ToLower(draft.Name+draft.Description), "604330") || strings.Contains(strings.ToLower(draft.Description), "product number") {
			t.Fatal(draft)
		}
	}
	a := procurementEvidence{Title: "CUTTING DISCS 100X2.5X16 25 PCS", Category: "Marine_Air_Tools"}
	b := procurementEvidence{Title: "CUTTING DISCS 125X3X22 50 PCS", Category: a.Category}
	if calibrationValidation(a) != calibrationValidation(b) {
		t.Fatal("size variants leaked across the family split")
	}
	if len(catalogProfiles) != 231 {
		t.Fatal(len(catalogProfiles))
	}
	seen := map[catalogWeights]bool{}
	for _, weights := range catalogProfiles {
		if !validCatalogWeights(weights) || seen[weights] {
			t.Fatal(weights)
		}
		seen[weights] = true
	}
}

func TestCalibrationCountsRanksBeyondTwelveAsMisses(t *testing.T) {
	rows := make([]procurementEvidence, 13)
	for i := range rows {
		rows[i] = procurementEvidence{Signals: map[string]float64{"title": 1}}
	}
	rows[12].ASIN = "target"
	result := evaluateProfile([]calibrationProbe{{"target", rows}}, catalogProfiles[0])
	if result.MRR != 0 || result.Recall != 0 || result.Top1 != 0 || result.Retrieved != 0 {
		t.Fatal(result)
	}
}
