package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	errCatalog = errors.New("catalog unavailable")
	errEmbed   = errors.New("embedder unavailable")
)

type app struct {
	db, procurementDB         *pgxpool.Pool
	client                    *http.Client
	embedURL                  string
	slots, exact, diagnostics chan struct{}
	timeout                   time.Duration
	exactTimeout              time.Duration
	metrics                   *searchMetrics
	started                   time.Time
	databaseConnection        *localDBConnection
}

type item struct {
	ASIN        string   `json:"asin"`
	Title       string   `json:"title"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	Price       *float64 `json:"price_usd"`
	Score       *float64 `json:"score,omitempty"`
}

type embeddingResponse struct {
	Version    string    `json:"version"`
	Dimensions int       `json:"dimensions"`
	Vector     []float32 `json:"vector"`
}

func (a *app) embed(ctx context.Context, query string) (embeddingResponse, error) {
	endpoint := "/embed"
	if query == "" {
		endpoint = "/readyz"
	}
	return a.callEmbed(ctx, endpoint, query)
}

func (a *app) callEmbed(ctx context.Context, endpoint, query string) (embeddingResponse, error) {
	method := http.MethodGet
	var body io.Reader
	if query != "" {
		method = http.MethodPost
		payload, err := json.Marshal(map[string]string{"text": query})
		if err != nil {
			return embeddingResponse{}, err
		}
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.embedURL+endpoint, body)
	if err != nil {
		return embeddingResponse{}, fmt.Errorf("%w: %v", errEmbed, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.client.Do(req)
	if err != nil {
		return embeddingResponse{}, fmt.Errorf("%w: %w", errEmbed, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return embeddingResponse{}, fmt.Errorf("%w: HTTP %d", errEmbed, res.StatusCode)
	}
	var out embeddingResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 32<<10)).Decode(&out); err != nil {
		return embeddingResponse{}, fmt.Errorf("%w: %v", errEmbed, err)
	}
	return out, nil
}

type rowReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func catalogVersion(ctx context.Context, db rowReader) (string, error) {
	var version string
	err := db.QueryRow(ctx, "SELECT embedding_version FROM catalog_state WHERE singleton AND published").Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errCatalog
	}
	return version, err
}

func (a *app) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *app) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
	defer cancel()
	version, err := catalogVersion(ctx, a.db)
	if err == nil {
		var remote embeddingResponse
		remote, err = a.embed(ctx, "")
		if err == nil && (remote.Version != version || remote.Dimensions != 384) {
			err = fmt.Errorf("%w: catalog model mismatch", errEmbed)
		}
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "not_ready", "catalog or embedding service is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "embedding_version": version})
}

func (a *app) find(w http.ResponseWriter, r *http.Request) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_query", "invalid query encoding")
		return
	}
	p, err := parseSearch(values)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	var policy *rankingPolicy
	if r.Method == http.MethodPost {
		policy, err = readRanking(w, r, p)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_ranking", err.Error())
			return
		}
	}
	var timing searchTiming
	if a.metrics != nil {
		counts := a.metrics.start(p.Mode)
		tracked := &statusWriter{ResponseWriter: w, status: 499}
		w = tracked
		defer func() { a.metrics.finish(counts, tracked.status, tracked.busy, timing) }()
	}
	if !acquire(a.slots) {
		busy(w)
		return
	}
	defer func() { <-a.slots }()

	timeout := a.timeout
	if p.Mode == "exact" {
		if !acquire(a.exact) {
			busy(w)
			return
		}
		defer func() { <-a.exact }()
		timeout = a.exactTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	started := time.Now()
	limit := p.Limit
	if policy != nil {
		p.Limit = policy.Window
	}
	result, err := a.runSearch(ctx, p, nil)
	timing = result.TimingMS
	if err != nil {
		handleError(w, err)
		return
	}
	if policy != nil {
		rankStart := time.Now()
		ranked := rerank(result, *policy, limit, p.Query)
		timing.Rerank = millis(time.Since(rankStart))
		timing.Total = millis(time.Since(started))
		ranked.Timing = timing
		ranked.Query = inspectQuery(result.statement, result.args, p)
		writeJSON(w, http.StatusOK, ranked)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *app) searchVector(ctx context.Context, query, version string) (string, embeddingResponse, error) {
	result, err := a.embed(ctx, query)
	if err != nil {
		return "", embeddingResponse{}, err
	}
	if result.Version != version {
		return "", embeddingResponse{}, fmt.Errorf("%w: catalog model mismatch", errEmbed)
	}
	vector, err := vectorLiteral(result.Vector)
	if err != nil {
		return "", embeddingResponse{}, fmt.Errorf("%w: %v", errEmbed, err)
	}
	return vector, result, nil
}

func (a *app) searchTransaction(ctx context.Context, p searchParams, query func(pgx.Tx) error) error {
	tx, err := a.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	deadline, _ := ctx.Deadline()
	timeoutMS := strconv.FormatInt(max(1, time.Until(deadline).Milliseconds()), 10)
	if p.Mode == "ann" || p.Mode == "hybrid" {
		_, err = tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true),
			set_config('hnsw.ef_search', $2, true), set_config('hnsw.iterative_scan', 'strict_order', true)`,
			timeoutMS, strconv.Itoa(p.EF))
	} else {
		_, err = tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", timeoutMS)
	}
	if err != nil {
		return err
	}
	if err := query(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *app) search(ctx context.Context, p searchParams, statement string, args []any) ([]item, error) {
	items := make([]item, 0, p.Limit)
	err := a.searchTransaction(ctx, p, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, statement, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var result item
			var score float64
			if err := rows.Scan(&result.ASIN, &result.Title, &result.Category, &result.Description, &result.Price, &score); err != nil {
				return err
			}
			result.Score = &score
			items = append(items, result)
		}
		return rows.Err()
	})
	return items, err
}

func (a *app) product(w http.ResponseWriter, r *http.Request) {
	asin := strings.ToUpper(r.PathValue("asin"))
	if !asinPattern.MatchString(asin) {
		writeError(w, http.StatusBadRequest, "invalid_asin", "ASIN must contain ten letters or digits")
		return
	}
	if !acquire(a.slots) {
		busy(w)
		return
	}
	defer func() { <-a.slots }()
	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()
	if _, err := catalogVersion(ctx, a.db); err != nil {
		handleError(w, err)
		return
	}
	var result item
	err := a.db.QueryRow(ctx, "SELECT asin, title, category, description, price::float8 FROM products WHERE asin = $1", asin).
		Scan(&result.ASIN, &result.Title, &result.Category, &result.Description, &result.Price)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "product_not_found", "product does not exist")
		return
	}
	if err != nil {
		handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", serveWeb)
	mux.HandleFunc("GET /search", serveWeb)
	mux.HandleFunc("GET /docs", serveWeb)
	mux.HandleFunc("GET /openapi.json", serveWeb)
	mux.HandleFunc("POST /v1/procurement/check", a.procurement)
	mux.HandleFunc("POST /v1/procurement/calibrate", a.calibrateProcurement)
	mux.HandleFunc("GET /v1/procurement/items", a.savedProcurement)
	mux.HandleFunc("POST /v1/procurement/items", a.procurement)
	mux.HandleFunc("POST /v1/items/check", a.procurement)
	mux.HandleFunc("POST /v1/items/calibrate", a.calibrateProcurement)
	mux.HandleFunc("GET /v1/items/tuning", a.catalogTuning)
	mux.HandleFunc("GET /v1/items", a.savedProcurement)
	mux.HandleFunc("POST /v1/items", a.procurement)
	mux.HandleFunc("GET /architecture", serveWeb)
	mux.HandleFunc("GET /ranking", serveWeb)
	mux.HandleFunc("GET /assets/{name}", serveWeb)
	mux.HandleFunc("GET /v1/observability", a.observability)
	mux.HandleFunc("POST /v1/lab/database", a.showLocalDatabase)
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("GET /readyz", a.ready)
	mux.HandleFunc("GET /v1/search", a.find)
	mux.HandleFunc("POST /v1/search/rank", a.find)
	mux.HandleFunc("GET /v1/search/explain", a.explain)
	mux.HandleFunc("GET /v1/search/sql", searchSQLPreview)
	mux.HandleFunc("GET /v1/search/trace", a.traceSearch)
	mux.HandleFunc("GET /v1/products/{asin}", a.product)
	return mux
}

func acquire(slots chan struct{}) bool {
	select {
	case slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func busy(w http.ResponseWriter) {
	if tracked, ok := w.(*statusWriter); ok {
		tracked.busy = true
	}
	w.Header().Set("Retry-After", "1")
	writeError(w, http.StatusServiceUnavailable, "busy", "search capacity is full")
}

func millis(duration time.Duration) float64 {
	return float64(duration.Microseconds()) / 1000
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "message": message})
}

func searchError(err error) (status int, code, message string) {
	var pgError *pgconn.PgError
	var netError net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded),
		errors.As(err, &netError) && netError.Timeout(),
		errors.As(err, &pgError) && pgError.Code == "57014":
		return http.StatusGatewayTimeout, "timeout", "search deadline exceeded"
	case errors.Is(err, context.Canceled):
		return 499, "canceled", "search canceled"
	case errors.Is(err, errCatalog):
		return http.StatusServiceUnavailable, "catalog_unavailable", "catalog has not been published"
	case errors.Is(err, errEmbed):
		slog.Warn("embedding dependency error", "error", err)
		return http.StatusServiceUnavailable, "embedding_unavailable", "embedding service is unavailable"
	default:
		if errors.As(err, &pgError) {
			slog.Error("database query failed", "sqlstate", pgError.Code)
		} else {
			slog.Error("database request failed", "type", fmt.Sprintf("%T", err))
		}
		return http.StatusServiceUnavailable, "database_unavailable", "database request failed"
	}
}

func handleError(w http.ResponseWriter, err error) {
	status, code, message := searchError(err)
	if status == 499 {
		return
	}
	if code == "embedding_unavailable" {
		w.Header().Set("Retry-After", "1")
	}
	writeError(w, status, code, message)
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func run() error {
	settings := url.Values{
		"inflight":    {env("SEARCH_MAX_INFLIGHT", "12")},
		"connections": {env("SEARCH_DB_CONNECTIONS", "12")},
	}
	inflight, err := integer(settings, "inflight", 12, 1, 256)
	if err != nil {
		return err
	}
	connections, err := integer(settings, "connections", 12, 1, 128)
	if err != nil {
		return err
	}
	timeout, err := time.ParseDuration(env("SEARCH_TIMEOUT", "3s"))
	if err != nil || timeout < time.Millisecond || timeout > time.Minute {
		return errors.New("SEARCH_TIMEOUT must be between 1ms and 1m")
	}
	exactTimeout, err := time.ParseDuration(env("EXACT_TIMEOUT", "30s"))
	if err != nil || exactTimeout < timeout || exactTimeout > 5*time.Minute {
		return errors.New("EXACT_TIMEOUT must be at least SEARCH_TIMEOUT and at most 5m")
	}
	embedURL := strings.TrimRight(env("EMBED_URL", "http://127.0.0.1:8090"), "/")
	parsedURL, err := url.Parse(embedURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" ||
		parsedURL.Path != "" || parsedURL.User != nil || parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return errors.New("EMBED_URL must be an HTTP origin")
	}

	config, err := pgxpool.ParseConfig("")
	if err != nil {
		return errors.New("invalid PostgreSQL configuration")
	}
	config.MaxConns = int32(connections)
	config.MinConns = 0
	config.ConnConfig.ConnectTimeout = 3 * time.Second
	config.ConnConfig.RuntimeParams["application_name"] = "catalog-api"
	// Avoid cached generic plans because filter selectivity varies across search requests.
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return errors.New("could not initialize PostgreSQL pool")
	}
	defer db.Close()
	var procurementDB *pgxpool.Pool
	if password := os.Getenv("PROCUREMENT_DB_PASSWORD"); password != "" {
		writeConfig := config.Copy()
		writeConfig.ConnConfig.User, writeConfig.ConnConfig.Password = "procurement_writer", password
		writeConfig.ConnConfig.RuntimeParams["application_name"] = "procurement-api"
		writeConfig.MaxConns = min(config.MaxConns, 4)
		procurementDB, err = pgxpool.NewWithConfig(ctx, writeConfig)
		if err != nil {
			return errors.New("could not initialize procurement database pool")
		}
		defer procurementDB.Close()
	}
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxConnsPerHost:     inflight,
		MaxIdleConnsPerHost: inflight,
		IdleConnTimeout:     30 * time.Second,
	}
	defer transport.CloseIdleConnections()
	var databaseConnection *localDBConnection
	if os.Getenv("LAB_DB_CONNECTION_UI") == "1" && config.ConnConfig.User == "catalog_reader" {
		port, err := strconv.ParseUint(os.Getenv("LAB_DB_HOST_PORT"), 10, 16)
		if err != nil || port == 0 {
			return errors.New("invalid LAB_DB_HOST_PORT")
		}
		databaseConnection = &localDBConnection{
			Host: "127.0.0.1", Port: uint16(port), Database: config.ConnConfig.Database,
			User: config.ConnConfig.User, Password: config.ConnConfig.Password,
		}
	}
	a := &app{
		databaseConnection: databaseConnection, procurementDB: procurementDB,
		db: db, client: &http.Client{Transport: transport, Timeout: 2 * time.Second}, embedURL: embedURL,
		metrics: newSearchMetrics(), started: time.Now(),
		slots: make(chan struct{}, inflight), exact: make(chan struct{}, 1), diagnostics: make(chan struct{}, 1), timeout: timeout, exactTimeout: exactTimeout,
	}
	tuningCtx, cancelTuning := context.WithTimeout(ctx, 3*time.Second)
	a.loadCatalogTuning(tuningCtx)
	cancelTuning()
	if procurementDB != nil {
		workCtx, cancelWorker := context.WithCancel(ctx)
		workerDone := make(chan struct{})
		go func() { defer close(workerDone); a.runProcurementEmbeddings(workCtx) }()
		defer func() { cancelWorker(); <-workerDone }()
	}
	server := &http.Server{
		Addr: ":8080", Handler: a.routes(), ReadHeaderTimeout: 3 * time.Second,
		IdleTimeout: 30 * time.Second, WriteTimeout: exactTimeout + 5*time.Second, MaxHeaderBytes: 8 << 10,
	}

	done := make(chan error, 1)
	go func() {
		slog.Info("catalog API listening", "address", server.Addr)
		done <- server.ListenAndServe()
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		deadline, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := server.Shutdown(deadline); err != nil {
			_ = server.Close()
			return err
		}
		return nil
	}
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		client := http.Client{Timeout: 2 * time.Second}
		response, err := client.Get("http://127.0.0.1:8080/readyz")
		if err != nil {
			os.Exit(1)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("catalog API stopped", "error", err)
		os.Exit(1)
	}
}
