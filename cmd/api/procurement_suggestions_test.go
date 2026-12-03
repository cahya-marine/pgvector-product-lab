package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Exercise the real migrations twice, including after duplicate ASIN/spec rows
// exist. A dedicated session uses only temporary tables and indexes.
func TestProcurementSuggestionsPostgres(t *testing.T) {
	dsn := os.Getenv("CATALOG_TEST_DSN")
	if dsn == "" {
		t.Skip("set CATALOG_TEST_DSN for the PostgreSQL fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
	exec := func(q string) {
		t.Helper()
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	load := func(name string) string {
		t.Helper()
		b, err := os.ReadFile("../../sql/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	exec("CREATE TEMP TABLE products(asin text PRIMARY KEY); INSERT INTO products VALUES ('B123456789')")
	base, _, _ := strings.Cut(load("002_procurement.sql"), "\\getenv")
	exec(strings.Replace(base, "CREATE TABLE IF NOT EXISTS", "CREATE TEMP TABLE IF NOT EXISTS", 1) + "COMMIT;")
	catalog := load("003_procurement_catalog_fields.sql")
	suggestions := load("004_procurement_suggestions.sql")
	exec(catalog)
	exec("CREATE UNIQUE INDEX procurement_catalog_asin_idx ON procurement_items(catalog_asin) WHERE catalog_asin IS NOT NULL")
	exec(suggestions)
	vectors, _, _ := strings.Cut(load("005_procurement_vectors.sql"), "GRANT UPDATE")
	exec("SET search_path=pg_temp,public")
	exec(vectors + "COMMIT;")
	exec("ALTER TABLE procurement_items RENAME TO master_barang")
	exec("ALTER TABLE products RENAME TO catalog_links")
	exec("ALTER TABLE master_barang ADD COLUMN asin text GENERATED ALWAYS AS ('M' || lpad(id::text,9,'0')) STORED")
	exec("ALTER TABLE master_barang ADD COLUMN title text GENERATED ALWAYS AS (name) STORED, ADD COLUMN search_document tsvector GENERATED ALWAYS AS (to_tsvector('english',name || ' ' || description)) STORED")
	exec(`CREATE TEMP VIEW products AS SELECT asin,name AS title,category,description,price,embedding,
		to_tsvector('english',name || ' ' || description) AS search_document FROM master_barang WHERE embedding IS NOT NULL`)
	server := &app{procurementDB: pool, slots: make(chan struct{}, 2), timeout: 3 * time.Second, embedURL: "http://embed.test"}
	api := server.routes()
	post := func(path, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/procurement/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: HTTP %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	first := `{"sku":"NEW-1","title":"Headset","asin":"B123456789"}`
	second := strings.Replace(first, "NEW-1", "NEW-2", 1)
	list := func() []savedProcurementItem {
		t.Helper()
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/procurement/items", nil))
		var result struct {
			Items []savedProcurementItem `json:"items"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Items == nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return result.Items
	}
	if items := list(); len(items) != 0 {
		t.Fatal(items)
	}
	var receipt savedProcurementItem
	if err := json.Unmarshal([]byte(post("items", first, 201)), &receipt); err != nil || receipt.ID < 1 || receipt.EmbeddingStatus != "pending" || receipt.Title != "Headset" || receipt.CreatedAt.IsZero() || receipt.Price != nil || receipt.ASIN == nil || *receipt.ASIN != "B123456789" {
		t.Fatal(receipt, err)
	}
	if items := list(); len(items) != 1 || items[0].ID != receipt.ID || items[0].SKU != receipt.SKU {
		t.Fatal(items)
	}
	if reply := post("check", second, 200); !strings.Contains(reply, `"status":"review"`) {
		t.Fatal(reply)
	}
	v := make([]float32, 384)
	v[0] = 1
	server.client = documentClient(t, v, "model-v1", nil)
	if worked, err := server.fillProcurementEmbedding(ctx); err != nil || !worked {
		t.Fatal(worked, err)
	}
	if items := list(); len(items) != 1 || items[0].EmbeddingStatus != "ready" || items[0].EmbeddingVersion == nil || *items[0].EmbeddingVersion != "model-v1" {
		t.Fatal(items)
	}
	different := `{"sku":"NEW-3","title":"Wireless travel audio"}`
	if reply := post("check", different, 200); !strings.Contains(reply, `"kind":"hybrid"`) || !strings.Contains(reply, `"hybrid_score":`) {
		t.Fatal(reply)
	}
	server.client = documentClient(t, v, "model-v2", nil)
	if reply := post("check", different, 200); strings.Contains(reply, `"kind":"hybrid"`) {
		t.Fatal(reply)
	}
	if reply := post("items", second, 201); !strings.Contains(reply, `"embedding_status":"ready"`) {
		t.Fatal(reply)
	}
	if reply := post("items", second, 409); !strings.Contains(reply, `"kind":"same_sku"`) {
		t.Fatal(reply)
	}
	spec := `{"sku":"SPEC-1","title":"Headset","family":"Headset","material":"Plastic","size":"8","unit":"cm"}`
	post("items", spec, 201)
	post("items", strings.Replace(spec, "SPEC-1", "SPEC-2", 1), 201)
	post("items", `{"sku":"INVALID-LINK","title":"Headset","asin":"B999999999"}`, 400)
	if items := list(); len(items) != 4 || items[0].SKU != "SPEC-2" {
		t.Fatal(items)
	}
	// Newly saved names must also be found by spelling alone, before embedding.
	exec("UPDATE master_barang SET name='A/C UNIT AIR TREATMEN', category='Marine_Air_Tools', embedding=NULL, embedding_version=NULL WHERE sku='NEW-1'")
	for _, category := range []string{"Marine_Air_Tools", "Marine_Environmental"} {
		draft := `{"sku":"VERIFY-ZZ","title":"Ac UNIT AIR TREATMEN","category":"` + category + `"}`
		var result procurementCheck
		if err := json.Unmarshal([]byte(post("check", draft, 200)), &result); err != nil {
			t.Fatal(err)
		}
		if result.Status != "review" || !slices.ContainsFunc(result.Matches, func(m procurementMatch) bool {
			return m.SKU == "NEW-1" && m.SpellingField == "title"
		}) {
			t.Fatalf("%s: %+v", category, result)
		}
	}
	exec("SET search_path=pg_temp")
	exec("ALTER TABLE master_barang RENAME TO procurement_items")
	exec(catalog)
	exec(suggestions)
	exec("SET search_path=pg_temp,public")
	exec(vectors + "COMMIT;")
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM procurement_items").Scan(&n); err != nil || n != 4 {
		t.Fatal(n, err)
	}
}
