package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestAudienceFromProcurementDraft(t *testing.T) {
	draft := procurementInput{Name: "winter clothes", Category: "Clothing_Shoes_and_Jewelry"}
	for _, tc := range []struct {
		desc string
		want *apparelAudience
	}{
		{"for adult", &adults}, {"untuk dewasa", &adults}, {"for girls", &children},
		{"kids with adult supervision", &children}, {"men and kids", nil}, {"waterproof", nil},
		{"men", &men}, {"for men", &men}, {"MEN’S", &men}, {"mens", &men}, {"untuk pria", &men},
		{"women", &women}, {"for women, not for men", &women}, {"men and women", &adults},
	} {
		draft.Description = tc.desc
		if got := requestedAudience(draft); got != tc.want {
			t.Errorf("description %q: %v", tc.desc, got)
		}
	}
	if q := apparelTitleQuery(draft.Name, &adults); !strings.HasPrefix(q, "winter & (") || !strings.Contains(q, "jacket") {
		t.Fatal(q)
	}
	draft.Description = "for adult"
	toddler := procurementEvidence{Title: "Toddler Baby Boy Outfit Clothes Fall Winter Clothing", Description: "Warm clothes for children", Category: draft.Category}
	if got := referenceSignals(draft, &toddler)["description"]; got != 0 {
		t.Fatalf("function word contributed %v", got)
	}
	adult := procurementEvidence{Audience: "adult", Title: "Women's winter jacket", Description: "Warm lining", Category: draft.Category}
	got := referenceSignals(draft, &adult)
	if got["title"] != 1 || got["description"] != 1 {
		t.Fatal(got)
	}
	draft.Category = "Electronics"
	if requestedAudience(draft) != nil {
		t.Fatal("apparel policy applied outside clothing")
	}
}

func TestMenTitleAndScoring(t *testing.T) {
	for _, title := range []string{"men", "for men", "Men’s", "pria"} {
		draft := procurementInput{Name: title, Category: "Clothing_Shoes_and_Jewelry"}
		if requestedAudience(draft) != &men || apparelTitleQuery(title, &men) != strings.Join(men.terms, " | ") {
			t.Fatalf("audience-only title %q", title)
		}
	}
	p := procurementInput{Name: "Men’s winter clothes", Description: "for adult", Category: "Clothing_Shoes_and_Jewelry"}
	if requestedAudience(p) != &men {
		t.Fatal("generic description lost specific title")
	}
	item := procurementEvidence{Title: "Mens winter jacket", Audience: "men", Category: p.Category}
	for _, desc := range []string{"for men", "untuk pria", "for adult"} {
		p.Description = desc
		s := referenceSignals(p, &item)
		if s["title"] != 1 || s["description"] != 1 {
			t.Fatalf("wrong coverage %q: %v", desc, s)
		}
	}
	if audienceTerm(women.key, "men") || audienceTerm(men.key, "women") {
		t.Fatal("mixed gender evidence")
	}
}

// Set CATALOG_TEST_DSN to run against PostgreSQL. All fixture writes target a
// temporary table on a single transaction and roll back at the end.
func TestPostgresWinterClothesForAdult(t *testing.T) {
	dsn := os.Getenv("CATALOG_TEST_DSN")
	if dsn == "" {
		t.Skip("set CATALOG_TEST_DSN to run the PostgreSQL fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `CREATE TEMP TABLE products(asin text PRIMARY KEY,title text,description text,
	category text DEFAULT 'Clothing_Shoes_and_Jewelry',price numeric,
	search_document tsvector GENERATED ALWAYS AS (to_tsvector('english'::regconfig, title || ' ' || description)) STORED)`)
	if err != nil {
		t.Fatal(err)
	}
	const baby = "B09FJZSM3F"
	data := [][]any{
		{baby, "Toddler Baby Boy Outfit Clothes Hoodie Fall Winter Clothing", "Winter clothes for cold days; adult supervision required"},
		{"ADULT00001", "Women's winter jacket", "Snow resistant"},
		{"ADULT00002", "Winter clothes", "For adults"},
		{"UNKNOWN001", "Winter clothes", "Warm for everyone"},
		{"CHILD00001", "Winter clothes for children", "Also sold in adult sizes"},
		{"UNKNOWN002", "Winter clothes", "Not for adults"},
		{"SUMMER0001", "Men's summer shirt", "For adults"},
	}
	for i := 0; i < 16; i++ {
		data = append(data, []any{string(rune('a' + i)), "Infant winter clothes", "Winter clothes for toddler boys"})
	}
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"pg_temp", "products"}, []string{"asin", "title", "description"}, pgx.CopyFromRows(data))
	if err != nil {
		t.Fatal(err)
	}
	draft := procurementInput{Name: "winter clothes", Description: "for adult", Category: "Clothing_Shoes_and_Jewelry"}
	for _, asin := range []string{"", baby, "ADULT00002"} {
		rows, err := titleCandidates(ctx, tx, draft, asin, requestedAudience(draft))
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 {
			t.Fatalf("ASIN %s: got %v", asin, rows)
		}
		for _, p := range rows {
			if !strings.HasPrefix(p.ASIN, "ADULT") || p.Audience != "adult" {
				t.Fatal(p)
			}
		}
		if asin == "ADULT00002" && rows[0].Evidence != "asin" {
			t.Fatal(rows)
		}
	}
	conflict, err := findUnmatchedASIN(ctx, tx, baby)
	if err != nil || conflict == nil || conflict.ASIN != baby {
		t.Fatal(conflict, err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO products (asin,title,description) VALUES
		('MEN0000001','Men’s winter jacket','Insulated'),
		('MEN0000002','Winter parka','Made for men'),
		('WOM0000001','Women’s winter coat','Size guide for men'),
		('KID0000001','Boy winter coat','Based on our mens collection'),
		('UNI0000001','Unisex winter jacket','Warm'),
		('NEG0000001','Winter clothes','Not for men')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, desc := range []string{"men", "mens", "for men", "untuk pria"} {
		draft.Description = desc
		rows, err := titleCandidates(ctx, tx, draft, baby, requestedAudience(draft))
		if err != nil || len(rows) != 2 {
			t.Fatalf("%q: %v %v", desc, rows, err)
		}
		for _, row := range rows {
			if !strings.HasPrefix(row.ASIN, "MEN") || row.Audience != "men" {
				t.Fatal(row)
			}
		}
	}

	draft.Name, draft.Description = "men", ""
	rows, err := titleCandidates(ctx, tx, draft, "MEN0000002", requestedAudience(draft))
	if err != nil || len(rows) != 3 || rows[0].ASIN != "MEN0000002" || rows[0].Evidence != "asin" {
		t.Fatalf("men-only shortlist: %v %v", rows, err)
	}

	_, err = tx.Exec(ctx, `INSERT INTO products(asin,title,description)
		SELECT 'plain'||i, 'Mens winter jacket','Everyday wear' FROM generate_series(1,20) AS n(i)
		UNION ALL SELECT 'INSULATED1','Winter coat for men','Waterproof fleece lining'
		UNION ALL SELECT 'TODDLER001','Toddler winter coat','Waterproof fleece lining for men'`)
	if err != nil {
		t.Fatal(err)
	}
	draft.Name, draft.Description = "winter clothes", "waterproof fleece lining for men"
	rows, err = titleCandidates(ctx, tx, draft, baby, requestedAudience(draft))
	if err != nil || len(rows) != 12 || rows[0].ASIN != "INSULATED1" || rows[0].Signals["description"] != 1 {
		t.Fatalf("feature ranking: %v %v", rows, err)
	}
	for _, r := range rows {
		if r.ASIN == "TODDLER001" || r.ASIN == baby {
			t.Fatal("audience bypass", r)
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO products(asin,title,category,description) VALUES
		('FEATURE001','VX900','Electronics','Foldable headband with noise cancellation'),
		('DECOY00001','Supplier label','Electronics','Travel accessory')`)
	if err != nil {
		t.Fatal(err)
	}
	draft = procurementInput{Name: "Supplier label", Category: "Electronics", Description: "foldable headband noise cancellation"}
	rows, err = titleCandidates(ctx, tx, draft, "", nil)
	if err != nil || len(rows) != 2 || rows[0].ASIN != "FEATURE001" {
		t.Fatalf("independent description retrieval: %v %v", rows, err)
	}

}
