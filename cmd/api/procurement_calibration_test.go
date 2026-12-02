package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
