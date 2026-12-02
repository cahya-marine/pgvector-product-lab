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
		SELECT id FROM products WHERE sku IS NOT NULL AND embedding IS NULL AND embedding_retry_at<=now()
		ORDER BY embedding_retry_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
	) UPDATE products p SET embedding_retry_at=now()+interval '30 seconds'
	FROM next WHERE p.id=next.id RETURNING p.id,p.title,p.category,p.description,p.embedding_retry_at`).Scan(&id, &title, &category, &description, &lease)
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
	_, err = a.procurementDB.Exec(ctx, `UPDATE products SET embedding=$1::text::vector,embedding_version=$2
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

// Exact identifiers and rule matches take precedence. A semantic lookup only
// fills remaining slots and never participates in the unique-SKU constraint.
func (a *app) addSemanticMatches(ctx context.Context, draft procurementInput, result *procurementCheck) {
	if len(result.Matches) >= 8 {
		result.SemanticStatus = "full"
		return
	}
	result.SemanticStatus = "unavailable"
	ctx, cancel := context.WithTimeout(ctx, min(time.Second, a.timeout/2))
	defer cancel()
	// An empty master and a master awaiting its first embedding have no
	// searchable rows. Avoid an inference request in both cases.
	var ready bool
	if err := a.procurementDB.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM products WHERE sku IS NOT NULL AND embedding IS NOT NULL)").Scan(&ready); err != nil {
		return
	}
	if !ready {
		result.SemanticStatus = "no_vectors"
		return
	}
	v, version, err := a.procurementVector(ctx, draft.Name, draft.Category, draft.Description)
	if err != nil {
		return
	}
	statement := `SELECT sku,title,category,description,COALESCE(catalog_asin,''), 1 - (embedding <=> $1::text::vector)
	FROM products p`
	where := ` WHERE sku IS NOT NULL AND embedding IS NOT NULL AND embedding_version=$2
	AND ($3::text='' OR lower(replace(category,'_',' '))=lower(replace($3,'_',' ')))`
	args := []any{v, version, draft.Category}
	if audience := requestedAudience(draft); audience != nil {
		statement += ` CROSS JOIN LATERAL (SELECT regexp_replace(p.title,$6,' ','gi') AS t,
			regexp_replace(p.description,$6,' ','gi') AS d) clean`
		where += ` AND clean.t !~* $5 AND (clean.t ~* $4 OR
			(clean.d ~* $4 AND clean.d !~* $5 AND ($7='' OR clean.t !~* $7)))`
		args = append(args, audiencePatterns(audience)...)
	}
	rows, err := a.procurementDB.Query(ctx, statement+where+` ORDER BY embedding <=> $1::text::vector LIMIT 16`, args...)
	if err != nil {
		return
	}
	defer rows.Close()
	seen := make(map[string]bool, len(result.Matches))
	for _, item := range result.Matches {
		seen[item.SKU] = true
	}
	var extra []procurementMatch
	for rows.Next() {
		var item procurementMatch
		var desc string
		var cosine float64
		if err := rows.Scan(&item.SKU, &item.Name, &item.Category, &desc, &item.CatalogASIN, &cosine); err != nil {
			return
		}
		if seen[item.SKU] || cosine < 0.70 || len(result.Matches)+len(extra) >= 8 {
			continue
		}
		item.Cosine = &cosine
		item.Kind = "semantic"
		item.Signals = referenceSignals(draft, &procurementEvidence{Title: item.Name, Category: item.Category, Description: desc})
		item.ConfidenceScore = defaultConfidence(item.Signals)
		item.Rank = len(result.Matches) + len(extra) + 1
		extra = append(extra, item)
	}
	if rows.Err() != nil {
		return
	}
	result.SemanticStatus = "checked"
	result.Matches = append(result.Matches, extra...)
	result.Total += int64(len(extra))
	if len(extra) > 0 && result.Status == "clear" {
		result.Status = "review"
	}
}
