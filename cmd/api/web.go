package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"net/http"
	"strings"

	swaggerFiles "github.com/swaggo/files"
)

//go:embed web/index.html web/architecture.html web/app.css web/app.js web/architecture.css web/architecture.js web/learning.js web/ranking.html web/ranking.css web/ranking.js web/ranking-core.js web/vector-guide.js web/procurement.html web/procurement.css web/procurement.js web/swagger.html web/swagger-init.js web/openapi.json
var webFiles embed.FS

type webAsset struct {
	body []byte
	mime string
	etag string
}

var webAssets = map[string]webAsset{
	"swagger.html":         loadAsset("swagger.html", "text/html; charset=utf-8"),
	"openapi.json":         loadAsset("openapi.json", "application/json; charset=utf-8"),
	"swagger-init.js":      loadAsset("swagger-init.js", "application/javascript; charset=utf-8"),
	"swagger-ui-bundle.js": assetFromBytes(swaggerFiles.FileSwaggerUIBundleJs, "application/javascript; charset=utf-8"),
	"swagger-ui.css":       assetFromBytes(swaggerFiles.FileSwaggerUICSS, "text/css; charset=utf-8"),
	"ranking.html":         loadAsset("ranking.html", "text/html; charset=utf-8"),
	"ranking.css":          loadAsset("ranking.css", "text/css; charset=utf-8"),
	"vector-guide.js":      loadAsset("vector-guide.js", "application/javascript; charset=utf-8"),
	"ranking-core.js":      loadAsset("ranking-core.js", "application/javascript; charset=utf-8"),
	"ranking.js":           loadAsset("ranking.js", "application/javascript; charset=utf-8"),
	"":                     loadAsset("procurement.html", "text/html; charset=utf-8"),
	"index.html":           loadAsset("index.html", "text/html; charset=utf-8"),
	"procurement.js":       loadAsset("procurement.js", "application/javascript; charset=utf-8"),
	"procurement.css":      loadAsset("procurement.css", "text/css; charset=utf-8"),
	"app.css":              loadAsset("app.css", "text/css; charset=utf-8"),
	"app.js":               loadAsset("app.js", "application/javascript; charset=utf-8"),
	"architecture.html":    loadAsset("architecture.html", "text/html; charset=utf-8"),
	"architecture.css":     loadAsset("architecture.css", "text/css; charset=utf-8"),
	"architecture.js":      loadAsset("architecture.js", "application/javascript; charset=utf-8"),
	"learning.js":          loadAsset("learning.js", "application/javascript; charset=utf-8"),
}

func loadAsset(name, mime string) webAsset {
	body, err := webFiles.ReadFile("web/" + name)
	if err != nil {
		panic(err)
	}
	// The guided lab also opens directly from the unpacked project, where
	// its stylesheet and scripts are siblings. HTTP serves them under /assets/.
	if name == "ranking.html" {
		body = bytes.ReplaceAll(body, []byte(`href="./`), []byte(`href="/assets/`))
		body = bytes.ReplaceAll(body, []byte(`src="./`), []byte(`src="/assets/`))
	}
	return assetFromBytes(body, mime)
}

func assetFromBytes(body []byte, mime string) webAsset {
	return webAsset{body: body, mime: mime, etag: fmt.Sprintf("\"%x\"", sha256.Sum256(body))}
}

func serveWeb(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if r.URL.Path == "/docs" {
		name = "swagger.html"
	} else if r.URL.Path == "/openapi.json" {
		name = "openapi.json"
	} else if r.URL.Path == "/search" {
		name = "index.html"
	} else if r.URL.Path == "/architecture" {
		name = "architecture.html"
	} else if r.URL.Path == "/ranking" {
		name = "ranking.html"
	} else if name == "architecture.html" || name == "ranking.html" || name == "index.html" || name == "swagger.html" || name == "openapi.json" {
		http.NotFound(w, r)
		return
	}
	asset, ok := webAssets[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", asset.mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	policy := "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	if r.URL.Path == "/docs" {
		policy = strings.Replace(policy, "img-src 'self'", "img-src 'self' data:", 1) + "; style-src-attr 'unsafe-inline'"
	}
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", asset.etag)
	if r.Header.Get("If-None-Match") == asset.etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method != http.MethodHead {
		_, _ = w.Write(asset.body)
	}
}
