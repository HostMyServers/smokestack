package main

import (
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"net/http"
	"regexp"
	"strings"
)

// maxJSONBytes bounds a request body. The routes with a larger payload are
// listed in bodyLimit and set their own limit.
const maxJSONBytes = 1 << 20

var inlineScript = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// contentPolicy allows the scripts this binary ships and no other: its own
// files, and the inline block of each page by hash. Styles stay open because
// the pages set style attributes throughout.
func contentPolicy(pages fs.FS) (string, error) {
	names, err := fs.Glob(pages, "*.html")
	if err != nil {
		return "", err
	}
	var hashes strings.Builder
	for _, name := range names {
		b, err := fs.ReadFile(pages, name)
		if err != nil {
			return "", err
		}
		for _, m := range inlineScript.FindAllSubmatch(b, -1) {
			sum := sha256.Sum256(m[1])
			hashes.WriteString(" 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'")
		}
	}
	return "default-src 'self'; script-src 'self'" + hashes.String() +
		"; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'" +
		"; base-uri 'none'; form-action 'self'; frame-ancestors 'none'", nil
}

func bodyLimit(path string) int64 {
	switch path {
	case "/api/v1/ingest":
		return maxIngestBytes
	case "/api/v1/admin/update/upload":
		return maxPackageBytes + 1<<20
	}
	return maxJSONBytes
}

// withHardening stands in front of every route, so that a page served as a
// plain file (/admin.html) is protected like the address that leads to it.
func withHardening(policy string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", policy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, bodyLimit(r.URL.Path))
		}
		next.ServeHTTP(w, r)
	})
}
