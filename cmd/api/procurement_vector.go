package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Same document representation as worker/metadata.py for imported products.
func procurementDocument(name, category, description string) string {
	clean := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	desc := []rune(clean(description))
	return fmt.Sprintf("%s. %s. %s", clean(name), clean(strings.ReplaceAll(category, "_", " ")), string(desc[:min(320, len(desc))]))
}

func (a *app) procurementVector(ctx context.Context, name, category, description string) (literal, version string, err error) {
	if a.client == nil {
		return "", "", errEmbed
	}
	out, err := a.callEmbed(ctx, "/embed/document", procurementDocument(name, category, description))
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(out.Version) == "" {
		return "", "", fmt.Errorf("%w: missing embedding version", errEmbed)
	}
	literal, err = vectorLiteral(out.Vector)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", errEmbed, err)
	}
	return literal, out.Version, nil
}

// Claim commits before inference. An expired lease is eligible after a crash.
// The final compare-and-set prevents a stale worker from replacing a newer claim.
func (a *app) fillProcurementEmbedding(ctx context.Context) (bool, error) {
	var id int64
	var title, category, description string
	var lease time.Time
	err := a.procurementDB.QueryRow(ctx, `WITH next AS (
		SELECT id FROM master_barang WHERE embedding IS NULL AND embedding_retry_at<=now()
		ORDER BY embedding_retry_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
	) UPDATE master_barang p SET embedding_retry_at=now()+interval '30 seconds'
	FROM next WHERE p.id=next.id RETURNING p.id,p.name,p.category,p.description,p.embedding_retry_at`).Scan(&id, &title, &category, &description, &lease)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	v, version, err := a.procurementVector(ctx, title, category, description)
	if err != nil {
		return false, err
	}
	_, err = a.procurementDB.Exec(ctx, `UPDATE master_barang SET embedding=$1::text::vector,embedding_version=$2
	WHERE id=$3 AND embedding IS NULL AND embedding_retry_at=$4`, v, version, id, lease)
	return err == nil, err
}

func (a *app) runProcurementEmbeddings(ctx context.Context) {
	for ctx.Err() == nil {
		job, cancel := context.WithTimeout(ctx, 5*time.Second)
		worked, err := a.fillProcurementEmbedding(job)
		cancel()
		if worked {
			continue
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("procurement embedding retry deferred", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// Use the search page's query embedding and RRF SQL for product suggestions.
func (a *app) addHybridMatches(ctx context.Context, draft procurementInput, result *procurementCheck) {
	result.SemanticStatus = "unavailable"
	ctx, cancel := context.WithTimeout(ctx, min(1500*time.Millisecond, a.timeout/2))
	defer cancel()
	query := strings.TrimSpace(draft.Name + " " + draft.Description)
	p := searchParams{Query: query, Category: draft.Category, Mode: "hybrid", Limit: 100, Candidates: 100, EF: 100}
	var version, vector string
	var embedded embeddingResponse
	err := errEmbed
	if a.client != nil {
		embedded, err = a.embed(ctx, query)
	}
	if err == nil {
		version = embedded.Version
		vector, err = vectorLiteral(embedded.Vector)
	}
	if err != nil || version == "" {
		p.Mode = "lexical"
	}
	statement, args := searchSQL(p, vector)
	filter := "true"
	if p.Mode == "hybrid" {
		args = append(args, version)
		filter = fmt.Sprintf("m.embedding_version=$%d", len(args))
	}
	if audience := requestedAudience(draft); audience != nil {
		patterns := audiencePatterns(audience)
		offset := len(args)
		args = append(args, patterns[0], patterns[1], patterns[3], patterns[2])
		filter += fmt.Sprintf(` AND regexp_replace(m.name,$%d,' ','gi') !~* $%d
			AND (regexp_replace(m.name,$%d,' ','gi') ~* $%d OR
			(regexp_replace(m.description,$%d,' ','gi') ~* $%d
			AND regexp_replace(m.description,$%d,' ','gi') !~* $%d
			AND ($%d='' OR regexp_replace(m.name,$%d,' ','gi') !~* $%d)))`,
			offset+4, offset+2, offset+4, offset+1, offset+4, offset+1,
			offset+4, offset+2, offset+3, offset+4, offset+3)
	}
	// Match the products view using the writer connection's master table access.
	// The shared search SQL resolves this CTE as its catalogue source.
	statement = "WITH products AS NOT MATERIALIZED (SELECT asin,title,category,description,price,embedding,search_document FROM master_barang WHERE embedding IS NOT NULL) SELECT m.sku,m.name,m.category,m.description,coalesce(m.catalog_asin,'')," +
		"m.family,coalesce(m.size_um,0),m.material,m.specification,h.score " +
		"FROM (" + statement + ") h JOIN master_barang m USING(asin) WHERE " +
		filter + " ORDER BY h.score DESC,h.asin LIMIT 12"
	tx, err := a.procurementDB.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, "SELECT set_config('hnsw.ef_search','100',true), set_config('hnsw.iterative_scan','strict_order',true)"); err != nil {
		return
	}
	rows, err := tx.Query(ctx, statement, args...)
	if err != nil {
		return
	}
	seen := make(map[string]int, len(result.Matches))
	for i, m := range result.Matches {
		seen[m.SKU] = i
	}
	var extra []procurementMatch
	updates := make(map[int]float64)
	for rows.Next() {
		var item procurementMatch
		var desc string
		var size int64
		var score float64
		if err := rows.Scan(&item.SKU, &item.Name, &item.Category, &desc, &item.CatalogASIN,
			&item.Family, &size, &item.Material, &item.Specification, &score); err != nil {
			rows.Close()
			return
		}
		item.Kind = "similar_product"
		if p.Mode == "hybrid" {
			item.HybridScore = &score
			item.Kind = "hybrid"
		}
		if i, exists := seen[item.SKU]; exists {
			if p.Mode == "hybrid" {
				updates[i] = score
			}
			continue
		}
		item.Signals = referenceSignals(draft, &procurementEvidence{Title: item.Name, Category: item.Category, Description: desc})
		if size > 0 {
			item.SizeMM = procurementSizeMM(size)
		}
		extra = append(extra, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || tx.Commit(ctx) != nil {
		return
	}
	for i, score := range updates {
		result.Matches[i].HybridScore = &score
	}
	result.SemanticStatus = "checked"
	if p.Mode == "lexical" {
		result.SemanticStatus = "unavailable"
	}
	result.Matches = append(result.Matches, extra...)
	result.Total += int64(len(extra))
	if len(result.Matches) > 0 && result.Status == "clear" {
		result.Status = "review"
	}
}
