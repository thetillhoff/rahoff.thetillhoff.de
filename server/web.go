package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"strings"
)

//go:embed web/static
var staticFiles embed.FS

// The distroless image has no MIME database: register every file type that the site serves.
func init() {
	for ext, typ := range map[string]string{
		".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
		".svg": "image/svg+xml", ".webp": "image/webp", ".html": "text/html; charset=utf-8",
	} {
		mime.AddExtensionType(ext, typ)
	}
}

// assetVersion changes with every change of a static file. It is part of every asset address, so a cache
// (a browser, or Cloudflare, which keeps assets for hours) can never pair a new page with an old script or style.
var assetVersion = func() string {
	sum := sha256.New()
	fs.WalkDir(staticFiles, "web/static", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			body, _ := staticFiles.ReadFile(path)
			sum.Write([]byte(path))
			sum.Write(body)
		}
		return nil
	})
	return hex.EncodeToString(sum.Sum(nil))[:10]
}()

// staticURL is the address of a static file. Relative imports inside a script resolve below the same version.
func staticURL(file string) string { return "/static/" + assetVersion + "/" + file }

// staticHandler serves GET /static/{ver}/{file...}. Another version is a 404: the files of an older build are gone.
func staticHandler() http.Handler {
	sub, err := fs.Sub(staticFiles, "web/static")
	if err != nil {
		panic(err)
	}
	files := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("ver") != assetVersion {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		r.URL.Path = "/" + strings.TrimPrefix(r.PathValue("file"), "/")
		files.ServeHTTP(w, r)
	})
}
