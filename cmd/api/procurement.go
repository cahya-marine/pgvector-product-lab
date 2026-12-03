package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type procurementInput struct {
	SKU           string `json:"sku"`
	Name          string `json:"name,omitempty"`
	Title         string `json:"title,omitempty"`
	Category      string `json:"category,omitempty"`
	Description   string `json:"description,omitempty"`
	Price         string `json:"price,omitempty"`
	CatalogASIN   string `json:"asin,omitempty"`
	Family        string `json:"family"`
	Size          string `json:"size"`
	Unit          string `json:"unit"`
	Material      string `json:"material"`
	Specification string `json:"specification"`
	Review        string `json:"review_key,omitempty"`
	Reason        string `json:"variant_reason,omitempty"`

	sizeUM                                   int64
	familyKey, materialKey, specificationKey string
}

type procurementMatch struct {
	HybridScore   *float64 `json:"hybrid_score,omitempty"`
	SpellingField string   `json:"spelling_field,omitempty"`
	Cosine        *float64 `json:"cosine_similarity,omitempty"`
	matchRanking
	Signals       map[string]float64 `json:"signals"`
	SKU           string             `json:"sku"`
	Name          string             `json:"name"`
	CatalogASIN   string             `json:"asin,omitempty"`
	Category      string             `json:"category,omitempty"`
	Family        string             `json:"family"`
	SizeMM        string             `json:"size_mm"`
	Material      string             `json:"material"`
	Specification string             `json:"specification"`
	Kind          string             `json:"kind"`
	MaterialDiff  bool               `json:"material_diff"`
	SpecDiff      bool               `json:"specification_diff"`
}

type procurementCheck struct {
	SemanticStatus string                `json:"semantic_status,omitempty"`
	Status         string                `json:"status"`
	Total          int64                 `json:"total"`
	SizeMM         string                `json:"size_mm"`
	Matches        []procurementMatch    `json:"matches"`
	ReviewKey      string                `json:"review_key,omitempty"`
	Reference      *procurementReference `json:"reference,omitempty"`
}

var (
	procurementSKU   = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._/-]{0,63}$`)
	procurementSize  = regexp.MustCompile(`^[0-9]{1,7}(\.[0-9]{1,3})?$`)
	procurementPrice = regexp.MustCompile(`^[0-9]{1,10}(\.[0-9]{1,2})?$`)
)

func parseProcurementSize(size, unit string) (int64, error) {
	size = strings.ReplaceAll(strings.TrimSpace(size), ",", ".")
	multiplier := map[string]int64{"mm": 1, "cm": 10, "m": 1000}[unit]
	if multiplier == 0 || !procurementSize.MatchString(size) {
		return 0, errors.New("ukuran harus berupa angka dengan maksimal 3 desimal dan satuan mm, cm, atau m")
	}
	whole, fraction, _ := strings.Cut(size, ".")
	number, _ := strconv.ParseInt(whole, 10, 64)
	decimal, _ := strconv.ParseInt(fraction+strings.Repeat("0", 3-len(fraction)), 10, 64)
	micrometers := (number*1000 + decimal) * multiplier
	if micrometers < 1 || micrometers > 1000000000 {
		return 0, errors.New("ukuran harus lebih dari nol dan paling besar 1.000.000 mm")
	}
	return micrometers, nil
}

func procurementSizeMM(um int64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%d.%03d", um/1000, um%1000), "0"), ".")
}

func procurementKey(text string) string {
	return strings.Join(words(text), " ")
}

func (p *procurementInput) validate() error {
	p.SKU = strings.ToUpper(strings.TrimSpace(p.SKU))
	if !procurementSKU.MatchString(p.SKU) {
		return errors.New("SKU harus berisi 1–64 karakter alfanumerik, titik, garis bawah, garis miring, atau tanda hubung")
	}
	p.Title, p.Name = strings.TrimSpace(p.Title), strings.TrimSpace(p.Name)
	if p.Title != "" {
		if p.Name != "" && p.Name != p.Title {
			return errors.New("isi title atau name dengan judul yang sama")
		}
		p.Name = p.Title
	}
	p.CatalogASIN = strings.ToUpper(strings.TrimSpace(p.CatalogASIN))
	if p.CatalogASIN != "" && !asinPattern.MatchString(p.CatalogASIN) {
		return errors.New("ASIN katalog harus berisi 10 huruf atau angka")
	}
	p.Price = strings.ReplaceAll(strings.TrimSpace(p.Price), ",", ".")
	if p.Price != "" && !procurementPrice.MatchString(p.Price) {
		return errors.New("harga USD harus berupa angka nonnegatif dengan maksimal 2 desimal")
	}
	p.Description = strings.TrimSpace(p.Description)
	if utf8.RuneCountInString(p.Description) > 1500 || strings.ContainsFunc(p.Description, func(char rune) bool {
		return unicode.IsControl(char) && char != '\n' && char != '\r' && char != '\t'
	}) {
		return errors.New("deskripsi maksimal 1500 karakter")
	}
	for _, field := range []struct {
		value    *string
		label    string
		min, max int
	}{
		{&p.Name, "judul produk", 1, 500}, {&p.Category, "kategori", 0, 80}, {&p.Family, "jenis barang", 0, 80},
		{&p.Material, "bahan", 0, 80}, {&p.Specification, "spesifikasi", 0, 160},
		{&p.Reason, "alasan varian", 0, 300},
	} {
		*field.value = strings.TrimSpace(*field.value)
		length := utf8.RuneCountInString(*field.value)
		if length < field.min || length > field.max || strings.ContainsFunc(*field.value, unicode.IsControl) {
			return fmt.Errorf("%s harus berisi %d–%d karakter yang dapat ditampilkan", field.label, field.min, field.max)
		}
	}
	p.Size = strings.TrimSpace(p.Size)
	if p.Family == "" && p.Size == "" && p.Material == "" && p.Specification == "" {
		return nil
	}
	if p.Family == "" || p.Size == "" || p.Material == "" {
		return errors.New("isi jenis, ukuran, dan bahan jika memakai detail pemeriksaan spesifikasi")
	}
	p.familyKey, p.materialKey, p.specificationKey = procurementKey(p.Family), procurementKey(p.Material), procurementKey(p.Specification)
	switch p.familyKey {
	case "bolt", "bolts":
		p.familyKey = "baut"
	case "nut", "nuts":
		p.familyKey = "mur"
	}
	if p.familyKey == "" || p.materialKey == "" || (p.Specification != "" && p.specificationKey == "") {
		return errors.New("jenis, bahan dan spesifikasi yang diisi harus memuat huruf atau angka")
	}
	var err error
	p.sizeUM, err = parseProcurementSize(p.Size, p.Unit)
	return err
}

const procurementMatchesSQL = `
WITH candidates AS (
  SELECT id, sku, name, COALESCE(catalog_asin, '') AS catalog_asin, category, description,
         family, COALESCE(size_um, 0) AS size_um, material, specification,
         CASE WHEN sku = $3 THEN 'same_sku'
              WHEN catalog_asin = NULLIF($6, '') THEN 'same_asin'
              WHEN family_key = $1 AND size_um = NULLIF($2::bigint, 0)
                AND material_key = $4 AND specification_key = $5 THEN 'same_spec'
              WHEN family_key = $1 AND size_um = NULLIF($2::bigint, 0) THEN 'similar_spec'
              ELSE 'similar_title' END AS kind,
         material_key <> $4 AS material_diff, specification_key <> $5 AS spec_diff
  FROM master_barang
  WHERE (family_key = $1 AND size_um = NULLIF($2::bigint, 0))
     OR sku = $3 OR catalog_asin = NULLIF($6, '')
     OR (lower(btrim(name)) = lower(btrim($7)) AND (size_um IS NULL OR $2 = 0))
)
SELECT sku, name, catalog_asin, category, description, family, size_um, material, specification,
       kind, material_diff, spec_diff, count(*) OVER (), max(id) OVER ()
FROM candidates
ORDER BY CASE kind
  WHEN 'same_sku' THEN 0 WHEN 'same_asin' THEN 1 WHEN 'same_spec' THEN 2 ELSE 3 END, id DESC
LIMIT 8`

type procurementQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func checkProcurement(ctx context.Context, db procurementQuerier, p procurementInput) (procurementCheck, error) {
	result := procurementCheck{Status: "clear", Matches: []procurementMatch{}}
	if p.sizeUM > 0 {
		result.SizeMM = procurementSizeMM(p.sizeUM)
	}
	rows, err := db.Query(ctx, procurementMatchesSQL, p.familyKey, p.sizeUM, p.SKU, p.materialKey, p.specificationKey, p.CatalogASIN, p.Name)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	var newestID int64
	for rows.Next() {
		var match procurementMatch
		var description string
		var size int64
		if err := rows.Scan(&match.SKU, &match.Name, &match.CatalogASIN, &match.Category, &description, &match.Family, &size, &match.Material, &match.Specification,
			&match.Kind, &match.MaterialDiff, &match.SpecDiff, &result.Total, &newestID); err != nil {
			return result, err
		}
		if size > 0 {
			match.SizeMM = procurementSizeMM(size)
		}
		item := procurementEvidence{Title: match.Name, Description: description, Category: match.Category}
		match.Signals = referenceSignals(procurementInput{Name: p.Name, Description: p.Description, Category: p.Category}, &item)
		result.Matches = append(result.Matches, match)
	}
	if err := rows.Err(); err != nil || len(result.Matches) == 0 {
		return result, err
	}
	rankMaster(result.Matches)
	switch result.Matches[0].Kind {
	case "same_sku":
		result.Status = "duplicate"
	default:
		result.Status = "review"
		fields, _ := json.Marshal([]any{p.SKU, p.Name, p.Category, p.Description, p.Price, p.CatalogASIN, p.familyKey, p.sizeUM, p.materialKey, p.specificationKey, newestID, result.Total})
		result.ReviewKey = fmt.Sprintf("%x", sha256.Sum256(fields))
	}
	return result, nil
}

func (a *app) procurement(w http.ResponseWriter, r *http.Request) {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "invalid_input", "Kirim formulir sebagai application/json.")
		return
	}
	var draft procurementInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&draft); err != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_input", "Formulir JSON tidak valid.")
		return
	}
	if err := draft.validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	if a.procurementDB == nil {
		writeError(w, http.StatusServiceUnavailable, "procurement_unavailable", "Database master barang belum dikonfigurasi.")
		return
	}
	if !acquire(a.slots) {
		busy(w)
		return
	}
	defer func() { <-a.slots }()
	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()

	if r.URL.Path == "/v1/procurement/check" || r.URL.Path == "/v1/items/check" {
		result, err := checkProcurement(ctx, a.procurementDB, draft)
		if err != nil {
			handleError(w, err)
			return
		}
		reference := a.procurementReferences(ctx, draft)
		if draft.CatalogASIN != "" && reference.Status == "ready" && reference.UnmatchedASIN == nil &&
			(len(reference.Matches) == 0 || reference.Matches[0].Evidence != "asin") {
			writeError(w, http.StatusBadRequest, "invalid_asin", "ASIN belum ada di katalog impor. Periksa ASIN atau kosongkan kolomnya.")
			return
		}
		result.Reference = &reference
		a.addHybridMatches(ctx, draft, &result)
		a.mergeMasterReferences(ctx, draft, &result, reference)
		if err := a.addSpellingMatches(ctx, draft, &result); err != nil {
			handleError(w, err)
			return
		}
		rankMaster(result.Matches)
		result.Matches = result.Matches[:min(12, len(result.Matches))]
		writeJSON(w, http.StatusOK, result)
		return
	}
	a.saveProcurement(ctx, w, draft)
}

// Lexical and semantic candidates refer to the same master now. Return each
// SKU once so the form can show one suggestion list.
func (a *app) mergeMasterReferences(ctx context.Context, draft procurementInput, result *procurementCheck, reference procurementReference) {
	if len(reference.Matches) == 0 {
		return
	}
	asins := make([]string, 0, len(reference.Matches))
	evidence := make(map[string]procurementEvidence, len(reference.Matches))
	for _, item := range reference.Matches {
		asins = append(asins, item.ASIN)
		evidence[item.ASIN] = item
	}
	rows, err := a.procurementDB.Query(ctx, `SELECT asin,sku,name,category,family,
		COALESCE(size_um,0),material,specification FROM master_barang WHERE asin=ANY($1) ORDER BY id DESC`, asins)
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
		var asin string
		var size int64
		var item procurementMatch
		if err := rows.Scan(&asin, &item.SKU, &item.Name, &item.Category, &item.Family,
			&size, &item.Material, &item.Specification); err != nil {
			return
		}
		if seen[item.SKU] {
			continue
		}
		item.CatalogASIN = asin
		item.Kind = "similar_product"
		if draft.CatalogASIN == asin {
			item.Kind = "same_asin"
		}
		if size > 0 {
			item.SizeMM = procurementSizeMM(size)
		}
		item.Signals = evidence[asin].Signals
		extra = append(extra, item)
	}
	if rows.Err() != nil {
		return
	}
	result.Matches = append(result.Matches, extra...)
	result.Total += int64(len(extra))
	rankMaster(result.Matches)
	if len(result.Matches) > 12 {
		result.Matches = result.Matches[:12]
	}
	if len(result.Matches) > 0 && result.Status == "clear" {
		result.Status = "review"
	}
}

type savedProcurementItem struct {
	EmbeddingVersion *string   `json:"embedding_version"`
	EmbeddingStatus  string    `json:"embedding_status"`
	ID               int64     `json:"id"`
	SKU              string    `json:"sku"`
	Title            string    `json:"title"`
	Category         string    `json:"category"`
	Description      string    `json:"description"`
	Price            *string   `json:"price"`
	ASIN             *string   `json:"asin"`
	CreatedAt        time.Time `json:"created_at"`
}

const savedItemColumns = "id, sku, name, category, description, price::text, catalog_asin, created_at, embedding_version"

func readSavedItem(row pgx.Row) (savedProcurementItem, error) {
	var item savedProcurementItem
	err := row.Scan(&item.ID, &item.SKU, &item.Title, &item.Category, &item.Description, &item.Price, &item.ASIN, &item.CreatedAt, &item.EmbeddingVersion)
	item.EmbeddingStatus = "pending"
	if item.EmbeddingVersion != nil {
		item.EmbeddingStatus = "ready"
	}
	return item, err
}

func (a *app) savedProcurement(w http.ResponseWriter, r *http.Request) {
	if a.procurementDB == nil {
		writeError(w, http.StatusServiceUnavailable, "procurement_unavailable", "Database master barang belum dikonfigurasi.")
		return
	}
	if !acquire(a.slots) {
		busy(w)
		return
	}
	defer func() { <-a.slots }()
	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()
	rows, err := a.procurementDB.Query(ctx, "SELECT "+savedItemColumns+" FROM master_barang ORDER BY id DESC LIMIT 10")
	if err != nil {
		handleError(w, err)
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (savedProcurementItem, error) { return readSavedItem(row) })
	if err != nil {
		handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (a *app) saveProcurement(ctx context.Context, w http.ResponseWriter, p procurementInput) {
	// Reserve most of the request deadline for the durable insert.
	inline, cancel := context.WithTimeout(ctx, min(600*time.Millisecond, a.timeout/3))
	vector, version, _ := a.procurementVector(inline, p.Name, p.Category, p.Description)
	cancel()
	item, err := readSavedItem(a.procurementDB.QueryRow(ctx, `INSERT INTO master_barang
		(sku, name, family, family_key, size_um, material, material_key, specification, specification_key,
		 variant_reason, category, description, price, catalog_asin, embedding, embedding_version)
		VALUES ($1,$2,$3,$4,NULLIF($5::bigint, 0),$6,$7,$8,$9,$10,$11,$12,NULLIF($13, '')::numeric,NULLIF($14, ''),NULLIF($15::text,'')::vector,NULLIF($16::text,''))
		ON CONFLICT (sku) DO NOTHING RETURNING `+savedItemColumns,
		p.SKU, p.Name, p.Family, p.familyKey, p.sizeUM, p.Material, p.materialKey, p.Specification, p.specificationKey,
		p.Reason, p.Category, p.Description, p.Price, p.CatalogASIN, vector, version,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		result, err := checkProcurement(ctx, a.procurementDB, p)
		if err != nil {
			handleError(w, err)
			return
		}
		writeJSON(w, http.StatusConflict, result)
		return
	}
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) && pgError.Code == "23503" {
		writeError(w, http.StatusBadRequest, "invalid_asin", "ASIN belum ada di katalog impor. Periksa ASIN atau kosongkan kolomnya.")
		return
	}
	if err != nil {
		handleError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}
