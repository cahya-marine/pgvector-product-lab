package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type embeddingTransport func(*http.Request) (*http.Response, error)

func (f embeddingTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func documentClient(t *testing.T, vector []float32, version string, check func(string)) *http.Client {
	t.Helper()
	return &http.Client{Transport: embeddingTransport(func(req *http.Request) (*http.Response, error) {
		var d struct{ Text string }
		if req.Method != "POST" || (req.URL.Path != "/embed/document" && req.URL.Path != "/embed") || json.NewDecoder(req.Body).Decode(&d) != nil {
			t.Fatalf("unexpected document request: %s %s", req.Method, req.URL)
		}
		if check != nil {
			check(d.Text)
		}
		b, err := json.Marshal(embeddingResponse{Vector: vector, Version: version})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(b))), Header: make(http.Header)}, nil
	})}
}

func TestProcurementDocumentVector(t *testing.T) {
	v := make([]float32, 384)
	v[0] = 1
	desc := strings.Repeat("é", 321)
	want := "Travel headphones. Portable Audio. " + strings.Repeat("é", 320)
	for _, tc := range []struct {
		name    string
		vector  []float32
		version string
		ok      bool
	}{
		{"complete", v, "v1", true}, {"missing version", v, "", false}, {"bad dimension", v[:383], "v1", false}, {"zero vector", make([]float32, 384), "v1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := app{embedURL: "http://embed.test", client: documentClient(t, tc.vector, tc.version, func(got string) {
				if got != want {
					t.Fatalf("wrong document %q", got)
				}
			})}
			literal, version, err := a.procurementVector(context.Background(), " Travel   headphones ", "Portable_Audio", desc)
			if (err == nil) != tc.ok || (tc.ok && (version != "v1" || !strings.HasPrefix(literal, "[1,0,"))) || (!tc.ok && (literal != "" || version != "")) {
				t.Fatalf("unexpected result version=%q err=%v", version, err)
			}
		})
	}
}

func TestMasterHybridOrderKeepsIdentityFirst(t *testing.T) {
	high, low := 0.03, 0.015
	items := []procurementMatch{
		{SKU: "WORDS", Kind: "spelling", Signals: map[string]float64{"title": 1}, HybridScore: &low},
		{SKU: "MEANING", Kind: "hybrid", Signals: map[string]float64{"title": 0.3}, HybridScore: &high},
		{SKU: "EXACT", Kind: "same_sku", Signals: map[string]float64{"title": 0}},
	}
	rankMaster(items)
	if items[0].SKU != "EXACT" || items[1].SKU != "MEANING" || items[2].SKU != "WORDS" {
		t.Fatalf("hybrid order lost: %+v", items)
	}
}
