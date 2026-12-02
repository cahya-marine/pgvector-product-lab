//go:build onnx

package main

/*
#cgo LDFLAGS: -lonnxruntime -lcatalog_tokenizer -lm
#include <stdlib.h>
#include "native/encoder.c"
*/
import "C"
import (
	"errors"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"
	"unsafe"

	"productsearch.lab/cmd/embed/internal/httpapi"
)

func setting(key string, fallback int) int {
	if value := os.Getenv(key); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 64 {
			log.Fatalf("invalid %s", key)
		}
		return n
	}
	return fallback
}

func encode(text string) ([]float32, error) {
	input := C.CString(text)
	defer C.free(unsafe.Pointer(input))
	vector := make([]float32, 384)
	if C.encoder_run(input, (*C.float)(unsafe.Pointer(&vector[0]))) != 0 {
		return nil, errors.New("inference failed")
	}
	return vector, nil
}

func main() {
	if C.encoder_init(C.int(setting("EMBED_THREADS", 2))) != 0 {
		log.Fatal("cannot load embedding model")
	}
	if _, err := encode("embedding readiness check"); err != nil {
		log.Fatal(err)
	}
	if len(os.Args) == 2 && os.Args[1] == "self-test" {
		return
	}
	server := http.Server{Addr: ":8090", Handler: httpapi.Handler(encode, setting("EMBED_CONCURRENCY", 2)), ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}
	log.Fatal(server.ListenAndServe())
}
