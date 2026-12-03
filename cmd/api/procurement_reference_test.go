package main

import (
	"strings"
	"testing"
)

func TestMarineVariantPrecisionAndSemanticRanking(t *testing.T) {
	for _, category := range []string{"Marine_Ropes", "marine ropes", "MARINE ROPES"} {
		if !marineCategory(category) {
			t.Fatal(category)
		}
	}
	draft := procurementInput{Name: "ACERA AMUNDSEN SBA S60 27MM 220M", Category: "Marine_Ropes"}
	exact := procurementEvidence{Title: draft.Name, Category: draft.Category}
	coating := procurementEvidence{Title: draft.Name + " BLACK", Category: draft.Category}
	wrongSize := procurementEvidence{Title: "ACERA AMUNDSEN SBA S60 27MM 240M", Category: draft.Category}
	exact.Signals, coating.Signals, wrongSize.Signals = referenceSignals(draft, &exact), referenceSignals(draft, &coating), referenceSignals(draft, &wrongSize)
	if exact.Signals["title"] != 1 || coating.Signals["title"] >= 1 || wrongSize.Signals["title"] >= exact.Signals["title"] {
		t.Fatal(exact.Signals, coating.Signals, wrongSize.Signals)
	}
	rows := []procurementMatch{{SKU: "wrong", Kind: "semantic", Signals: wrongSize.Signals}, {SKU: "right", Kind: "semantic", Signals: exact.Signals}}
	rankMaster(rows)
	if rows[0].SKU != "right" {
		t.Fatal(rows)
	}
}

func TestCatalogReferenceSizeEvidence(t *testing.T) {
	const size = 100000 // 100 mm in micrometers
	for _, test := range []struct {
		text string
		want bool
	}{
		{"Baut stainless 100 mm", true},
		{"Hex bolt 100MM", true},
		{"Carbon bolt 10 cm", true},
		{"length 0,100 metres", true},
		{"length 0100.00 millimeters", true},
		{"M8 x 100mm", true},
		{"Bolt 1000 mm", false},
		{"Bolt 100.1 mm", false},
		{"Box of 100 bolts", false},
		{"Bolt 100mms", false},
		{"Bolt 1,100 mm", false}, // Do not match the suffix of a numeric token.
	} {
		if got := containsReferenceSize(test.text, size); got != test.want {
			t.Errorf("containsReferenceSize(%q) = %v, want %v", test.text, got, test.want)
		}
	}
	query := referenceSizeQuery(size)
	for _, term := range []string{`"100mm"`, `"100 mm"`, `"10 cm"`, `"0.1 m"`} {
		if !strings.Contains(query, term) {
			t.Errorf("reference candidate query missing %s: %s", term, query)
		}
	}
}

func TestProcurementSignalsKeepMissingInputDistinctFromMissingEvidence(t *testing.T) {
	draft := procurementInput{
		Name: "Hex bolt bolt", Description: "Coated steel", Category: "Tools_and_Home_Improvement",
		Material: "stainless steel", sizeUM: 100000,
	}
	item := procurementEvidence{
		Title: "Hex fastener", Description: "Stainless steel 10 cm", Category: "TOOLS AND HOME IMPROVEMENT",
	}
	got := referenceSignals(draft, &item)
	for key, want := range map[string]float64{"title": 0.5, "description": 0.5, "category": 1, "size": 0.5, "material": 1} {
		if value, ok := got[key]; !ok || value != want {
			t.Errorf("%s evidence = %v, want %v (%v)", key, value, want, got)
		}
	}
	item.Title += " 100 mm"
	if got := referenceSignals(draft, &item); got["size"] != 1 {
		t.Fatalf("size in the title should provide full evidence: %v", got)
	}
	if got := referenceSignals(procurementInput{Name: "Hex bolt"}, &procurementEvidence{Title: "washer"}); len(got) != 1 || got["title"] != 0 {
		t.Fatalf("unfilled fields should be excluded, while failed matching should score zero: %v", got)
	}
}

func TestDescriptionCoverageAndShortlist(t *testing.T) {
	draft := procurementInput{Name: "winter clothes", Description: "waterproof fleece lining for men", Category: "Clothing_Shoes_and_Jewelry"}
	basic := procurementEvidence{Title: "Men's winter clothes", Category: draft.Category, Audience: "men"}
	technical := procurementEvidence{ASIN: "WATERPROOF", Title: "Waterproof winter parka", Description: "Waterproof shell with fleece", Category: draft.Category, Audience: "men"}
	basic.Signals = referenceSignals(draft, &basic)
	technical.Signals = referenceSignals(draft, &technical)
	evidence := technical.DescriptionMatch
	if got := technical.Signals["description"]; got < 0.666 || got > 0.667 || strings.Join(evidence.InDescription, ",") != "waterproof,fleece" || strings.Join(evidence.Missing, ",") != "lining" || len(evidence.InTitle) != 0 {
		t.Fatalf("wrong coverage %v, %+v", got, evidence)
	}
	if basic.Signals["description"] != 0 {
		t.Fatal("audience alone received feature credit")
	}
	rows := make([]procurementEvidence, 40)
	for i := range rows {
		rows[i] = basic
	}
	rows[39] = technical
	got := rankReferences(rows)
	if len(got) != 12 || got[0].ASIN != technical.ASIN {
		t.Fatal("late description hit missed top 12")
	}
	titleOnly := procurementEvidence{Title: "Waterproof winter parka"}
	detail, score := compareDescription("waterproof", titleOnly)
	if score != 1 || strings.Join(detail.InTitle, ",") != "waterproof" {
		t.Fatal(detail, score)
	}
	if detail, _ := compareDescription("for the", titleOnly); detail != nil {
		t.Fatal(detail)
	}
}

func TestSuggestionRankAndConfidence(t *testing.T) {
	partial := map[string]float64{"title": 1, "description": 0.5, "category": 1}
	zero := map[string]float64{"title": 0}
	input := []procurementMatch{
		{SKU: "unknown", Kind: "similar_title"},
		{SKU: "first-tie", Kind: "similar_title", Signals: partial},
		{SKU: "pinned", Kind: "same_sku", Signals: zero},
		{SKU: "second-tie", Kind: "similar_title", Signals: partial},
		{SKU: "known-zero", Kind: "similar_title", Signals: zero},
	}
	rankMaster(input)
	for i, want := range []string{"pinned", "first-tie", "second-tie", "known-zero", "unknown"} {
		if input[i].SKU != want || input[i].Rank != i+1 {
			t.Fatalf("bad ranks: %+v", input)
		}
	}
	if input[0].ConfidenceScore == nil || *input[0].ConfidenceScore != 0 || *input[1].ConfidenceScore != 75 || input[4].ConfidenceScore != nil {
		t.Fatal(input)
	}
	catalog := rankReferences([]procurementEvidence{{Signals: partial}, {Evidence: "asin", Signals: zero}})
	if catalog[0].Rank != 1 || catalog[0].Evidence != "asin" || *catalog[1].ConfidenceScore != 75 || catalog[1].Rank != 2 {
		t.Fatal(catalog)
	}
}
