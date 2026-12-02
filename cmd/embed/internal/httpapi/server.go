package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

const version = "all-MiniLM-L6-v2@1110a243fdf4706b3f48f1d95db1a4f5529b4d41:fp32-mean-l2-96-v1"

func Handler(encode func(string) ([]float32, error), concurrency int) http.Handler {
	mux := http.NewServeMux()
	slots := make(chan struct{}, concurrency)
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"version": version, "dimensions": 384})
	})
	handle := func(limit int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var body struct{ Text string }
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, int64(limit*16)))
			if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF || strings.TrimSpace(body.Text) == "" || strings.ContainsRune(body.Text, 0) || utf8.RuneCountInString(body.Text) > limit {
				http.Error(w, "invalid_query", 400)
				return
			}
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				http.Error(w, "embedding_busy", 503)
				return
			}
			vector, err := encode(body.Text)
			if err != nil {
				http.Error(w, "embedding_failed", 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"version": version, "vector": vector})
		}
	}
	mux.HandleFunc("POST /embed", handle(256))
	mux.HandleFunc("POST /embed/document", handle(1024))
	return mux
}
