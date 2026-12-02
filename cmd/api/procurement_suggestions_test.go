package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migrate a legacy receipt, then exercise the HTTP handler against the unified
// products table. A dedicated session uses only temporary tables and indexes.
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
	// Reuse the catalog DDL, including its generated search document.
	exec("SET search_path=pg_temp,public")
	baseCatalog := load("001_catalog.sql")
	tableStart := strings.Index(baseCatalog, "CREATE TABLE IF NOT EXISTS products")
	tableEnd := strings.Index(baseCatalog, "CREATE TABLE IF NOT EXISTS catalog_state")
	exec(strings.Replace(baseCatalog[tableStart:tableEnd], "CREATE TABLE IF NOT EXISTS", "CREATE TEMP TABLE", 1))
	exec("INSERT INTO products(asin,title,category,description,embedding) VALUES ('B123456789','catalog','Audio','',array_fill(1.0::real, ARRAY[384])::vector)")
	exec("SET search_path=pg_temp")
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
	// Seed a pre-migration receipt and confirm both identities survive the merge.
	exec("INSERT INTO procurement_items(sku,name,family,family_key,material,material_key,catalog_asin) VALUES ('LEGACY','existing','','','','','B123456789')")
	merge, _, _ := strings.Cut(load("006_unify_products.sql"), "GRANT SELECT")
	exec(merge + "COMMIT;")
	var legacyID int64
	if err := pool.QueryRow(ctx, "SELECT id FROM products WHERE sku='LEGACY' AND catalog_asin='B123456789'").Scan(&legacyID); err != nil || legacyID != 1 {
		t.Fatal(legacyID, err)
	}
	exec("DELETE FROM products WHERE sku='LEGACY'")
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
	var persisted bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT FROM products WHERE id=$1 AND sku=$2 AND title=$3 AND catalog_asin=$4 AND asin IS NULL)", receipt.ID, receipt.SKU, receipt.Title, *receipt.ASIN).Scan(&persisted); err != nil || !persisted {
		t.Fatal("missing saved product", err)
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
	if reply := post("check", different, 200); !strings.Contains(reply, `"kind":"semantic"`) || !strings.Contains(reply, `"cosine_similarity":1`) {
		t.Fatal(reply)
	}
	server.client = documentClient(t, v, "model-v2", nil)
	if reply := post("check", different, 200); strings.Contains(reply, `"kind":"semantic"`) {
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
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM products WHERE sku IS NOT NULL").Scan(&n); err != nil || n != 4 {
		t.Fatal(n, err)
	}
}
