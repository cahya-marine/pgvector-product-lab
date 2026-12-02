package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProcurementNormalizeSizeAndSpecification(t *testing.T) {
	for _, test := range []struct{ size, unit string }{{"100", "mm"}, {"10", "cm"}, {"0,1", "m"}, {"100.000", "mm"}} {
		got, err := parseProcurementSize(test.size, test.unit)
		if err != nil || got != 100000 || procurementSizeMM(got) != "100" {
			t.Fatalf("%s %s = %v (%v)", test.size, test.unit, got, err)
		}
	}
	for _, test := range []struct{ size, unit string }{{"0", "mm"}, {"-1", "mm"}, {"1e2", "mm"}, {"0.0001", "mm"}, {"1", "in"}, {"1001", "m"}} {
		if _, err := parseProcurementSize(test.size, test.unit); err == nil {
			t.Errorf("%s %s should be invalid", test.size, test.unit)
		}
	}
	a := procurementInput{SKU: "bt-100", Name: "Baut A", Family: " BOLT ", Size: "10", Unit: "cm", Material: "Stainless Steel", Specification: "M8 · Kepala Hex"}
	b := procurementInput{SKU: "supplier-123", Name: "Baut dari supplier", Family: "baut", Size: "100", Unit: "mm", Material: "stainless-steel", Specification: "M8 kepala hex"}
	if err := a.validate(); err != nil {
		t.Fatal(err)
	}
	if err := b.validate(); err != nil {
		t.Fatal(err)
	}
	if a.SKU == b.SKU || a.familyKey != b.familyKey || a.sizeUM != b.sizeUM ||
		a.materialKey != b.materialKey || a.specificationKey != b.specificationKey {
		t.Fatalf("equivalent specifications should normalize identically: %+v / %+v", a, b)
	}
	b.Material = "Baja karbon"
	if err := b.validate(); err != nil || a.materialKey == b.materialKey {
		t.Fatalf("different materials must remain distinct: %+v (%v)", b, err)
	}
}

func TestProcurementRejectsMalformedRequestBeforeDatabase(t *testing.T) {
	handler := (&app{}).routes()
	for _, tc := range []struct {
		body, contentType string
		status            int
	}{
		{`{"sku":"bt-1","name":"Baut","family":"Baut","size":"100","unit":"mm","material":"Baja"}`, "application/json", 503},
		{`{"sku":"bt-1","name":"Baut","family":"Baut","size":"100","unit":"mm","material":"Baja"} {}`, "application/json", 400},
		{`{"sku":"bt-1","name":"Baut","family":"Baut","size":"100","unit":"mm","material":"Baja","force":true}`, "application/json", 400},
		{`{}`, "text/plain", 415},
	} {
		request := httptest.NewRequest(http.MethodPost, "/v1/procurement/check", strings.NewReader(tc.body))
		request.Header.Set("Content-Type", tc.contentType)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.status {
			t.Errorf("got %d for %s, expected %d", response.Code, tc.body, tc.status)
		}
	}
}

func TestProcurementCatalogFieldsWithoutDimensions(t *testing.T) {
	draft := procurementInput{
		SKU: "sku-new", Title: "Hex bolt", Category: "Tools_and_Home_Improvement",
		Description: "Fits M8 nut.\nFor outdoor use.", Price: "7,25", CatalogASIN: "b08abcde12",
	}
	if err := draft.validate(); err != nil {
		t.Fatal(err)
	}
	if draft.Name != draft.Title || draft.Price != "7.25" || draft.CatalogASIN != "B08ABCDE12" || draft.sizeUM != 0 {
		t.Fatalf("unexpected values: %+v", draft)
	}
	for _, tc := range []procurementInput{
		{SKU: "x", Title: "Bolt", Name: "Nut"},
		{SKU: "x", Title: "Bolt", Price: "-1.00"},
		{SKU: "x", Title: "Bolt", Price: "1.999"},
		{SKU: "x", Title: "Bolt", CatalogASIN: "not-an-asin"},
		{SKU: "x", Title: "Bolt", Family: "Baut", Size: "100", Unit: "mm"},
	} {
		if err := tc.validate(); err == nil {
			t.Errorf("accepted invalid draft: %+v", tc)
		}
	}
}
